//go:build sandbox

package tripay_test

import (
	"testing"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway/gatewaytest"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway/tripay"
)

// Run with `make sandbox-test`. Use the sandbox keys from Tripay's
// Simulator → Merchant page.
func TestSandbox(t *testing.T) {
	cred := gatewaytest.SandboxSecrets(t, domain.ProviderTripay, map[string]string{
		tripay.SecretAPIKey:       "TRIPAY_SANDBOX_API_KEY",
		tripay.SecretPrivateKey:   "TRIPAY_SANDBOX_PRIVATE_KEY",
		tripay.SecretMerchantCode: "TRIPAY_SANDBOX_MERCHANT_CODE",
	})
	gatewaytest.RunSandboxCheck(t, tripay.New(tripay.Options{}), cred)
}
