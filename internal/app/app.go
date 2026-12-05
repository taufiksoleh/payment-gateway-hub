// Package app wires the concrete implementations together. It is the only
// package that knows them all.
package app

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/taufiksoleh/payment-gateway-hub/internal/config"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway/doku"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway/duitku"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway/faspay"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway/ipaymu"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway/midtrans"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway/testgw"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway/tripay"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway/xendit"
	"github.com/taufiksoleh/payment-gateway-hub/internal/idempotency"
	"github.com/taufiksoleh/payment-gateway-hub/internal/metrics"
	"github.com/taufiksoleh/payment-gateway-hub/internal/notify"
	"github.com/taufiksoleh/payment-gateway-hub/internal/outbox"
	"github.com/taufiksoleh/payment-gateway-hub/internal/platform/circuit"
	"github.com/taufiksoleh/payment-gateway-hub/internal/platform/logging"
	"github.com/taufiksoleh/payment-gateway-hub/internal/platform/ratelimit"
	"github.com/taufiksoleh/payment-gateway-hub/internal/platform/ratelimit/redislimit"
	"github.com/taufiksoleh/payment-gateway-hub/internal/platform/secret"
	"github.com/taufiksoleh/payment-gateway-hub/internal/storage/memory"
	"github.com/taufiksoleh/payment-gateway-hub/internal/storage/postgres"
	"github.com/taufiksoleh/payment-gateway-hub/internal/transport/console"
	"github.com/taufiksoleh/payment-gateway-hub/internal/transport/httpapi"
	"github.com/taufiksoleh/payment-gateway-hub/internal/usecase"
	"github.com/taufiksoleh/payment-gateway-hub/migrations"
)

type App struct {
	cfg           config.Config
	log           *slog.Logger
	server        *http.Server
	metricsServer *http.Server // nil when METRICS_ADDR=off
	dispatcher    *notify.Dispatcher
	payments      *usecase.PaymentService
	compliance    *usecase.ComplianceService
	console       *usecase.ConsoleService
	repos         *repositories
	db            *sql.DB       // nil with in-memory storage
	redis         *redis.Client // nil without REDIS_URL
}

func New(ctx context.Context, cfg config.Config, log *slog.Logger) (*App, error) {
	a := &App{cfg: cfg, log: log}
	m := metrics.New()

	providerClient := gateway.DefaultHTTPClient()
	providerClient.Transport = logging.Transport(http.DefaultTransport, log)
	adapters := []gateway.Gateway{
		m.Gateway(midtrans.New(midtrans.Options{
			HTTPClient: providerClient,
			Endpoints:  gateway.Endpoints{Sandbox: cfg.MidtransSandboxURL},
		})),
		m.Gateway(xendit.New(xendit.Options{HTTPClient: providerClient, BaseURL: cfg.XenditBaseURL})),
		m.Gateway(doku.New(doku.Options{
			HTTPClient: providerClient,
			Endpoints:  gateway.Endpoints{Sandbox: cfg.DOKUSandboxURL},
		})),
		m.Gateway(tripay.New(tripay.Options{HTTPClient: providerClient})),
		m.Gateway(duitku.New(duitku.Options{HTTPClient: providerClient})),
		m.Gateway(ipaymu.New(ipaymu.Options{HTTPClient: providerClient})),
		m.Gateway(faspay.New(faspay.Options{
			HTTPClient: providerClient,
			Endpoints:  gateway.Endpoints{Production: cfg.FaspayProductionURL},
		})),
	}
	if cfg.TestModeEnabled {
		adapters = append(adapters, m.Gateway(testgw.New()))
	}
	gateways := gateway.NewRegistry(adapters...)

	repos, err := a.openStorage(ctx)
	if err != nil {
		return nil, err
	}
	if err := a.openRedis(ctx); err != nil {
		if a.db != nil {
			_ = a.db.Close()
		}
		return nil, err
	}
	a.repos = repos
	if br, ok := repos.outbox.(outbox.BacklogReporter); ok {
		m.WatchBacklog(br, time.Now)
	}
	a.dispatcher = notify.NewDispatcher(m.Outbox(repos.outbox), repos.merchants, notify.NewSender(nil), log)

	health := circuit.New[usecase.ProviderKey](cfg.ProviderFailureThreshold, cfg.ProviderCooldown)
	m.WatchProviderHealth(health, time.Now)
	a.payments = usecase.NewPaymentService(usecase.PaymentServiceDeps{
		Payments:     m.Payments(repos.payments),
		Claims:       repos.orderClaims,
		Creds:        repos.creds,
		Gateways:     gateways,
		Routing:      repos.routing,
		Health:       health,
		Fees:         repos.fees,
		SavedMethods: repos.savedMethods,
		PublicURL:    cfg.PublicURL,
		Logger:       log,
	})

	a.compliance = usecase.NewComplianceService(usecase.ComplianceServiceDeps{Payments: repos.payments, Audit: repos.audit})

	merchants := usecase.NewMerchantService(usecase.MerchantServiceDeps{
		Merchants: repos.merchants,
		Keys:      repos.apiKeys,
		Creds:     repos.creds,
		Gateways:  gateways,
		Routing:   repos.routing,
	})
	webhooks := usecase.NewWebhookService(repos.webhooks)
	fees := usecase.NewFeeService(usecase.FeeServiceDeps{Fees: repos.fees, Settlements: repos.settlements, Gateways: gateways})
	links := usecase.NewLinkService(usecase.LinkServiceDeps{
		Links: repos.links, Fees: repos.fees, Routing: repos.routing, Merchants: repos.merchants,
		Payments: a.payments, Gateways: gateways, PublicURL: cfg.PublicURL,
	})
	reconciliation := usecase.NewReconciliationService(usecase.ReconciliationServiceDeps{
		Payments: repos.payments, Settlements: repos.settlements, Gateways: gateways,
	})
	a.console = usecase.NewConsoleService(repos.console, repos.merchants, nil)
	var backlog outbox.BacklogReporter
	if br, ok := repos.outbox.(outbox.BacklogReporter); ok {
		backlog = br
	}
	var consoleUI http.Handler
	if cfg.ConsoleEnabled {
		consoleUI = console.New(console.Deps{
			Console: a.console, Payments: a.payments, Merchants: merchants, Webhooks: webhooks, Links: links, Fees: fees,
			Reconciliation: reconciliation, Compliance: a.compliance, Backlog: backlog, Providers: gateways.Providers(),
			SignInLimiter: a.limiter(m, cfg.RateLimitConsoleSignInPerMin, "console_sign_in"),
			PublicURL:     cfg.PublicURL, SecureCookies: strings.HasPrefix(cfg.PublicURL, "https://"), TrustProxy: cfg.TrustProxy,
			Logger: log,
		})
	}

	router := httpapi.NewRouter(httpapi.Deps{
		Compliance:     a.compliance,
		Payments:       a.payments,
		Merchants:      merchants,
		Webhooks:       webhooks,
		Fees:           fees,
		Links:          links,
		Reconciliation: reconciliation,
		ConsoleUsers:   a.console,
		Console:        consoleUI,
		PublicURL:      cfg.PublicURL,
		Providers:      gateways.Providers(),
		AdminToken:     cfg.AdminToken,
		Idempotency:    repos.idempotency,
		RateLimits:     a.rateLimits(m),
		Logger:         log,
		Instrument:     m.HTTP,
	})

	a.server = &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           router,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      60 * time.Second, // provider calls can be slow
		IdleTimeout:       120 * time.Second,
	}

	if cfg.MetricsAddr != "off" {
		mux := http.NewServeMux()
		mux.Handle("GET /metrics", m.Handler())
		a.metricsServer = &http.Server{Addr: cfg.MetricsAddr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	}
	return a, nil
}

type repositories struct {
	payments     usecase.PaymentRepository
	orderClaims  usecase.OrderClaims
	routing      usecase.RoutingRepository
	settlements  usecase.SettlementRepository
	links        usecase.LinkRepository
	fees         usecase.FeeRepository
	savedMethods usecase.SavedMethodRepository
	audit        usecase.AuditRepository
	console      usecase.ConsoleRepository
	merchants    usecase.MerchantRepository
	apiKeys      usecase.APIKeyRepository
	creds        usecase.CredentialRepository
	webhooks     usecase.WebhookRepository
	outbox       outbox.Store
	idempotency  idempotency.Store
}

func (a *App) openStorage(ctx context.Context) (*repositories, error) {
	if a.cfg.DatabaseURL == "" {
		a.log.Warn("DATABASE_URL not set: using in-memory storage, data is lost on restart")
		ob := memory.NewOutbox(notify.EncodeEvent)
		payments := memory.NewPaymentRepo(ob)
		return &repositories{
			payments:     payments,
			settlements:  memory.NewSettlementRepo(payments),
			links:        memory.NewLinkRepo(payments),
			fees:         memory.NewFeeRepo(),
			savedMethods: memory.NewSavedMethodRepo(),
			audit:        memory.NewAuditRepo(),
			console:      memory.NewConsoleRepo(),
			orderClaims:  memory.NewOrderClaims(),
			routing:      memory.NewRoutingRepo(),
			merchants:    memory.NewMerchantRepo(),
			apiKeys:      memory.NewAPIKeyRepo(),
			creds:        memory.NewCredentialRepo(),
			webhooks:     ob,
			outbox:       ob,
			idempotency:  memory.NewIdempotencyStore(),
		}, nil
	}

	cipher, err := a.cipher(ctx)
	if err != nil {
		return nil, err
	}
	db, err := postgres.Open(ctx, a.cfg.DatabaseURL, postgres.PoolConfig{
		MaxOpenConns: a.cfg.DBMaxOpenConns,
		MaxIdleConns: a.cfg.DBMaxIdleConns,
	})
	if err != nil {
		return nil, err
	}
	if err := postgres.Migrate(ctx, db, migrations.FS); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrate: %w", err)
	}
	a.db = db

	ob := postgres.NewOutboxStore(db)
	payments := postgres.NewPaymentRepo(db, notify.EncodeEvent, cipher)
	return &repositories{
		payments:     payments,
		orderClaims:  postgres.NewOrderClaims(db),
		routing:      postgres.NewRoutingRepo(db),
		settlements:  postgres.NewSettlementRepo(db, payments),
		links:        postgres.NewLinkRepo(db),
		fees:         postgres.NewFeeRepo(db),
		savedMethods: postgres.NewSavedMethodRepo(db, cipher),
		audit:        postgres.NewAuditRepo(db),
		console:      postgres.NewConsoleRepo(db, cipher),
		merchants:    postgres.NewMerchantRepo(db),
		apiKeys:      postgres.NewAPIKeyRepo(db),
		creds:        postgres.NewCredentialRepo(db, cipher),
		webhooks:     ob,
		outbox:       ob,
		idempotency:  postgres.NewIdempotencyStore(db),
	}, nil
}

// RotateKeys re-encrypts stored data under the current key; see
// postgres.RotateKeys.
func RotateKeys(ctx context.Context, cfg config.Config) (postgres.RotationResult, error) {
	if cfg.DatabaseURL == "" {
		return postgres.RotationResult{}, errors.New("DATABASE_URL is required to rotate keys")
	}
	a := &App{cfg: cfg}
	c, err := a.cipher(ctx)
	if err != nil {
		return postgres.RotationResult{}, err
	}
	db, err := postgres.Open(ctx, cfg.DatabaseURL, postgres.PoolConfig{MaxOpenConns: 2, MaxIdleConns: 1})
	if err != nil {
		return postgres.RotationResult{}, err
	}
	defer db.Close()
	if err := postgres.Migrate(ctx, db, migrations.FS); err != nil {
		return postgres.RotationResult{}, fmt.Errorf("migrate: %w", err)
	}
	return postgres.RotateKeys(ctx, db, c)
}

// cipher builds the keyring from ENCRYPTION_KEY, or from the Vault-wrapped
// ENCRYPTION_KEY_VAULT, plus any retired keys.
func (a *App) cipher(ctx context.Context) (*secret.Cipher, error) {
	if a.cfg.EncryptionKeyVault == "" {
		c, err := secret.NewCipherFromBase64(a.cfg.EncryptionKey, a.cfg.RetiredKeys)
		if err != nil {
			return nil, fmt.Errorf("ENCRYPTION_KEY: %w", err)
		}
		return c, nil
	}
	key, err := secret.UnwrapWithVault(ctx, &http.Client{Timeout: 10 * time.Second},
		a.cfg.VaultAddr, a.cfg.VaultToken, a.cfg.VaultTransitKey, a.cfg.EncryptionKeyVault)
	if err != nil {
		return nil, fmt.Errorf("ENCRYPTION_KEY_VAULT: %w", err)
	}
	c, err := secret.NewCipherFromBase64(base64.StdEncoding.EncodeToString(key), a.cfg.RetiredKeys)
	if err != nil {
		return nil, fmt.Errorf("ENCRYPTION_KEYS_RETIRED: %w", err)
	}
	return c, nil
}

func (a *App) openRedis(ctx context.Context) error {
	if a.cfg.RedisURL == "" {
		return nil
	}
	opts, err := redis.ParseURL(a.cfg.RedisURL)
	if err != nil {
		return fmt.Errorf("REDIS_URL: %w", err)
	}
	client := redis.NewClient(opts)
	if err := client.Ping(ctx).Err(); err != nil {
		_ = client.Close()
		return fmt.Errorf("connect to redis: %w", err)
	}
	a.redis = client
	return nil
}

// Run serves HTTP until ctx is cancelled, then shuts down gracefully.
func (a *App) Run(ctx context.Context) error {
	dispatcherDone := make(chan struct{})
	go func() {
		defer close(dispatcherDone)
		a.dispatcher.Run(ctx)
	}()
	go a.housekeeping(ctx)
	go a.reconcileRefunds(ctx)

	errCh := make(chan error, 2)
	go func() {
		a.log.Info("http server listening", "addr", a.cfg.HTTPAddr)
		errCh <- a.server.ListenAndServe()
	}()
	if a.metricsServer != nil {
		go func() {
			a.log.Info("metrics server listening", "addr", a.cfg.MetricsAddr)
			errCh <- a.metricsServer.ListenAndServe()
		}()
	}

	select {
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
	}

	a.log.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), a.cfg.ShutdownTimeout)
	defer cancel()

	err := a.server.Shutdown(shutdownCtx)
	if a.metricsServer != nil {
		_ = a.metricsServer.Shutdown(shutdownCtx)
	}
	select { // undelivered webhooks stay in the outbox for the next start
	case <-dispatcherDone:
	case <-shutdownCtx.Done():
	}
	if a.db != nil {
		if cerr := a.db.Close(); cerr != nil {
			a.log.Warn("close database", "error", cerr)
		}
	}
	if a.redis != nil {
		_ = a.redis.Close()
	}
	return err
}

// refundReconcileAge leaves time for a refund request in flight to finish
// before its reservation is treated as stuck.
const refundReconcileAge = 5 * time.Minute

// reconcileRefunds settles stuck refund reservations every few minutes.
func (a *App) reconcileRefunds(ctx context.Context) {
	ticker := time.NewTicker(refundReconcileAge)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := a.payments.ReconcileRefunds(ctx, refundReconcileAge); err != nil && ctx.Err() == nil {
				a.log.WarnContext(ctx, "reconcile refunds", "error", err)
			}
		}
	}
}

// housekeeping purges expired idempotency keys and old delivered webhooks
// hourly. Correctness does not depend on it.
func (a *App) housekeeping(ctx context.Context) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			a.purge(ctx, "idempotency keys", func() (int64, error) {
				return a.repos.idempotency.Purge(ctx, now.Add(-idempotency.KeyTTL))
			})
			a.purge(ctx, "delivered webhooks", func() (int64, error) {
				return a.repos.outbox.Purge(ctx, now.Add(-outbox.DeliveredRetention))
			})
			a.purge(ctx, "expired console sessions", func() (int64, error) {
				return a.console.PurgeSessions(ctx)
			})
			if days := a.cfg.CustomerDataRetentionDays; days > 0 {
				a.purge(ctx, "expired customer data", func() (int64, error) {
					n, err := a.compliance.EraseExpiredCustomerData(ctx, time.Duration(days)*24*time.Hour)
					return int64(n), err
				})
			}
		}
	}
}

func (a *App) purge(ctx context.Context, what string, fn func() (int64, error)) {
	n, err := fn()
	if err != nil {
		a.log.WarnContext(ctx, "purge "+what, "error", err)
		return
	}
	if n > 0 {
		a.log.InfoContext(ctx, "purged "+what, "count", n)
	}
}

// rateLimits keeps buckets in Redis when REDIS_URL is set, so all instances
// share one limit, and in process memory otherwise.
func (a *App) rateLimits(m *metrics.Metrics) httpapi.RateLimits {
	cfg := a.cfg
	return httpapi.RateLimits{
		PerIP:       a.limiter(m, cfg.RateLimitIPPerMin, "ip"),
		PerMerchant: a.limiter(m, cfg.RateLimitMerchantPerMin, "merchant"),
		Admin:       a.limiter(m, cfg.RateLimitAdminPerMin, "admin"),
		TrustProxy:  cfg.TrustProxy,
	}
}

// limiter returns nil (no limit) when perMinute is zero.
func (a *App) limiter(m *metrics.Metrics, perMinute int, scope string) ratelimit.Limiter {
	if perMinute == 0 {
		return nil
	}
	burst := ratelimit.BurstFor(perMinute)
	if a.redis != nil {
		return m.Limiter(redislimit.New(a.redis, "hub:ratelimit:", perMinute, burst, a.log), scope)
	}
	return m.Limiter(ratelimit.NewTokenBucket(perMinute, burst), scope)
}
