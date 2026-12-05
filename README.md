# payment-gateway-hub

[![CI](https://github.com/taufiksoleh/payment-gateway-hub/actions/workflows/ci.yml/badge.svg)](https://github.com/taufiksoleh/payment-gateway-hub/actions/workflows/ci.yml)

One API for Indonesian payment gateways. Merchants sign up with the vendors
they want (**Midtrans**, **Xendit**, **DOKU**), give the hub their keys, and then
create payments, receive status updates and refund through a single,
consistent interface.

The hub never holds money. Funds settle directly from the vendor to the
merchant's own vendor account.

```
 Merchant app ──► payment-gateway-hub ──► Midtrans / Xendit / DOKU
      ▲                    │  ▲                    │
      └── signed webhook ──┘  └── vendor webhook ──┘
```

## Features

- Unified payment model: `virtual_account`, `qris`, `ewallet`, `retail_outlet`, `card`
- Unified status: `pending → paid / failed / expired / cancelled → partially_refunded / refunded`
- Merchants bring their own vendor accounts. Credentials, customer contact details and saved payment tokens are AES-256-GCM encrypted at rest, with key rotation and optional Vault-wrapped keys
- Personal data tools for Indonesia's UU PDP: customer data export and erasure, automatic retention, and an audit log of every change
- Verified vendor webhooks (Midtrans SHA-512, Xendit callback token, DOKU HMAC-SHA256)
- Signed outbound webhooks to merchants (`X-Hub-Signature`), delivered through a transactional outbox: never lost on a crash, retried with exponential backoff
- Idempotent payment creation per `order_id`
- Optimistic locking on payments: concurrent webhooks, syncs and refunds never overwrite each other
- Double-refund protection: the refund amount is reserved before the vendor is called
- `Idempotency-Key` header on payment and refund creation, so client retries never charge or refund twice
- Rate limiting per merchant, per client IP and on admin endpoints, with standard `RateLimit-*` headers
- API key rotation without downtime: old keys keep working through a grace period
- Routing rules per merchant with automatic failover: when a gateway errors or times out, the payment is created at the next one
- Provider health: gateway channels that keep failing are tried last until they recover
- Payment links with a hosted checkout page, and a status page for every payment that shows the customer how to pay (VA number, QRIS code) and the result
- Recurring payments: save a customer's e-wallet on the first payment, then charge it for subscriptions without the customer (Xendit)
- Checkout branding: your logo and colour on checkout and status pages
- Fee tables per vendor from your own contract: each payment's estimated fee, routing to the cheapest vendor, fee reports, and settlement lines charged differently flagged
- Settlement reconciliation: import each vendor's settlement report, match it to payments, and list what was paid but never settled, settled but unknown, or settled for the wrong amount. CSV exports for accounting
- Test mode: a built-in `test` provider that needs no vendor account. Simulate paid, failed, expired and cancelled payments, vendor outages and declines, with real webhooks
- Web console at `/console/` for merchants' teams (owner, developer, finance and viewer roles) and the hub's operators: payments, refunds, webhooks, gateways, keys, routing, reconciliation, links, fees, audit log and customer data, with two-factor sign-in
- SDKs for PHP, Node.js, Go and Python, a WooCommerce payment gateway and a Laravel package ([sdk](sdk), [plugins](plugins))
- Prometheus metrics on a separate port: HTTP, providers, payments, webhook delivery and backlog, rate limits
- Plain Go: standard library router, `database/sql`, `log/slog`, `html/template`. Few dependencies: pgx, the Prometheus client, go-redis and a QR encoder

## Supported channels

| Method | Midtrans | Xendit | DOKU (hosted checkout) | Tripay² | Duitku² | iPaymu² | Faspay² |
|---|---|---|---|---|---|---|---|
| `virtual_account` | bca, bni, bri, cimb, permata, mandiri¹ | bca, bni, bri, mandiri, permata, bsi, cimb | bca, mandiri, bri, bni, permata, cimb | bca, bni, bri, mandiri, permata, cimb, bsi | bca, bni, bri, mandiri, permata, cimb, bsi | bca, bni, bri, mandiri, permata, cimb, bsi | bca, bni, bri, mandiri, permata, cimb, bsi |
| `qris` | qris | qris | qris | qris | qris | qris | qris |
| `ewallet` | gopay, shopeepay | ovo, dana, shopeepay, linkaja | ovo, dana, shopeepay, linkaja | ovo, dana, shopeepay | ovo, dana, shopeepay, linkaja | — | ovo, dana, shopeepay, linkaja |
| `retail_outlet` | alfamart, indomaret | alfamart, indomaret | alfamart, indomaret | alfamart, indomaret | alfamart, indomaret | alfamart, indomaret | alfamart, indomaret |
| `card` | — | — | card | — | card | — | — |
| Refund API | ✅ | ✅ | — (dashboard) | — | — | — | — |

¹ Mandiri bill payment: the customer pays with `action.biller_code` (company
code) and `action.virtual_account_number` (bill key).

² Built from the vendors' documentation and tested against recorded
responses, but not yet run against their sandboxes. All four need the
customer's email; iPaymu and Faspay also need a phone number.

### Routing and failover

Leave `provider` out of `POST /v1/payments` and the hub picks the vendor from
your routing rules. If that vendor fails, the next one is tried:

```bash
curl -s -X PUT localhost:8080/v1/routing -H "Authorization: Bearer $API_KEY" -d '{
  "rules": [
    {"method": "qris", "providers": ["xendit", "midtrans"]},
    {"min_amount": 10000000, "providers": ["doku"]}
  ],
  "default": ["midtrans", "xendit"]
}'
```

- **Matching:** the first rule matching the payment's `method`, `channel`,
  `min_amount` and `max_amount` (all optional, inclusive) wins. If none
  matches, `default` applies. Vendors you haven't connected are skipped.
- **Failover:** an error, timeout or unsupported channel at one vendor moves
  on to the next. The payment then lists the vendors that failed in
  `provider_attempts`. A problem with your own input, such as a missing phone
  number for OVO, is returned at once.
- **Explicit `provider`:** only that vendor is used, with no failover.
- **Health:**
  - **When a channel is skipped:** after `PROVIDER_FAILURE_THRESHOLD`
    timeouts or 5xx answers in a row (default 5), it is tried last for
    `PROVIDER_COOLDOWN` (default 30s).
  - **Recovery:** the next payment after the cooldown probes it again.
  - **Where to see it:** `GET /v1/providers/health` and the
    `hub_provider_circuit_open` metric.
- **Why failing over after a timeout is safe:** the vendor that timed out may
  still have opened the payment. The customer never sees its payment
  instructions, so it can't be paid, and it expires.

### Recurring payments

For subscriptions and instalments, save the customer's e-wallet on the first
payment and charge it later without the customer:

```bash
# 1. First payment: the customer authorizes the wallet.
curl -s -X POST localhost:8080/v1/payments -H "Authorization: Bearer $API_KEY" -d '{
  "order_id": "SUB-2026-11", "provider": "xendit", "method": "ewallet", "channel": "ovo", "amount": 99000,
  "customer": {"phone": "+6281234567890"}, "save_payment_method": true, "customer_ref": "cust-42"
}'
#   → {..., "saved_method_id": "spm_..."}

# 2. Each month, once the first payment is paid:
curl -s -X POST localhost:8080/v1/payment-methods/spm_.../charges -H "Authorization: Bearer $API_KEY" \
  -H "Idempotency-Key: sub-cust-42-2026-12" -d '{"order_id": "SUB-2026-12", "amount": 99000}'
```

- **Status:** a method is `pending` until its first payment is paid, then
  `active`, or `revoked` after `DELETE /v1/payment-methods/{id}`.
- **Hidden token:** the vendor's token never leaves the hub.
- **Vendors:** supported through Xendit's reusable payment methods. Midtrans
  and DOKU answer `unsupported`, and routing skips them when
  `save_payment_method` is set.

### Personal data and security

**Encryption at rest.** Stored with AES-256-GCM under `ENCRYPTION_KEY`:
gateway credentials, customer name, email and phone, and saved payment
tokens.

**Customer requests (UU PDP):**
- **Export:** `GET /v1/customers/payments?email=` (or `phone=`) returns
  everything you hold about a customer. Phone numbers match in any Indonesian
  spelling.
- **Erase:** `POST /v1/customers/erase` with `{"email": ...}` or
  `{"phone": ...}` removes their details from payments and from undelivered
  webhooks. Amounts, statuses and order ids stay, as your financial records.

**Retention.** Set `CUSTOMER_DATA_RETENTION_DAYS` to erase customer details
from finished payments older than that, hourly.

**Audit log.** Every successful change (anything but `GET`) is recorded with
who made it, the route, the path, the status and the request id, never the
body. Read it with `GET /v1/audit-log`.

**Rotating the encryption key:**

1. Put a new key in `ENCRYPTION_KEY`.
2. Move the old one to `ENCRYPTION_KEYS_RETIRED` (comma-separated) and
   restart. Old data stays readable.
3. Re-encrypt everything with the new key:

   ```bash
   docker compose run --rm hub -rotate-keys
   ```

4. When it reports `unreadable=0`, remove the retired key.

**Keeping the key out of the environment.** Wrap it with Vault's transit
engine instead:

```bash
vault write -field=ciphertext transit/encrypt/hub plaintext=$(openssl rand -base64 32)
```

Set the result as `ENCRYPTION_KEY_VAULT`, with `VAULT_ADDR`, `VAULT_TOKEN`
and `VAULT_TRANSIT_KEY` (default `hub`). The hub unwraps the key once at
startup.

**SNAP.** `internal/gateway/snap` implements Bank Indonesia's SNAP request
and notification signatures, for adapters moving to vendors' SNAP endpoints.

### Fees

Enter each vendor's fees from your own contract, and the hub prices every
payment:

```bash
curl -s -X PUT localhost:8080/v1/fees/xendit -H "Authorization: Bearer $API_KEY" -d '{
  "tax_bps": 1100,
  "rules": [
    {"method": "qris", "max_amount": 500000, "bps": 0, "flat": 0},
    {"method": "qris", "bps": 70, "flat": 0},
    {"method": "virtual_account", "bps": 0, "flat": 4000}
  ]
}'
```

- **Rules:** the first rule matching the payment's method, optional channel
  and amount range applies. Percentages are basis points (70 = 0.7%), rounded
  up, with optional minimum and maximum fees. `tax_bps` adds tax on the fee
  (1100 = 11% PPN).
- **What it powers:**
  - **`estimated_fee`:** on every payment.
  - **Cheapest routing:** `"strategy": "cheapest"` in `PUT /v1/routing` tries
    the cheapest vendor first, still with failover.
  - **Checkout hint:** `"suggest_cheapest": true` on a payment link marks the
    cheapest channel, such as zero-MDR QRIS, as "Disarankan".
  - **Fee checks:** `fee_mismatched` in the reconciliation report lists
    settlement lines charged differently from your contract.
- **Fee report:** `GET /v1/fees/report?from=&to=` totals estimated and
  settled fees per vendor and method.

### Payment links and customer pages

For merchants who sell over WhatsApp or Instagram and have no checkout page:

```bash
curl -s -X POST localhost:8080/v1/payment-links -H "Authorization: Bearer $API_KEY" -d '{
  "amount": 75000,
  "description": "Kaos hitam ukuran L",
  "channels": [{"method": "qris", "channel": "qris"}, {"method": "virtual_account", "channel": "bca"}]
}'
#   → {"id":"plk_...","url":"http://localhost:8080/pay/plk_...","status":"active",...}
```

- **The link:** opens a checkout page where the customer picks a channel,
  optionally enters name, email and phone, and pays.
- **Amount:** omit `amount` and the customer enters it, e.g. for donations.
- **Single or multiple use:** links are single-use by default (closed once
  paid); `"single_use": false` keeps one open for many customers.
- **Choosing the vendor:** without `provider`, your routing rules pick the
  vendor, with failover.

**Status pages.** Every payment's `status_url` is a page for the customer:
- **While pending:** the virtual account number, a QRIS code (drawn by the hub
  even when the vendor only returns the QR text), the payment code, or a
  button to the e-wallet app. It refreshes until paid.
- **Afterwards:** the result.
- **Return address:** e-wallet and hosted flows send the customer back to it
  unless you set `return_url`.
- **Keep it private:** the URL is a secret like a password reset link, so
  share it only with that customer.
- **Language:** the pages are in Indonesian, have no JavaScript, and send no
  `Referer`.
- **Branding:** set `brand_color` (#rrggbb) and `logo_url` (https) with
  `PATCH /v1/settings` to show your colour and logo.

Set `PUBLIC_URL` to the address customers use to reach the hub (for example
`https://pay.example.com`), so links and status pages point there.

### Reconciliation

Each vendor pays out on its own schedule, with its own fees. Download the
settlement report from the vendor's dashboard as CSV and send it to the hub:

```bash
curl -s -X POST "localhost:8080/v1/settlements/imports?provider=xendit&filename=nov.csv" \
  -H "Authorization: Bearer $API_KEY" -H "Content-Type: text/csv" --data-binary @nov.csv
#   → {"lines":120,"imported":120,"matched":117,"unmatched":2,"mismatched":1,...}
```

- **Matching:** every vendor receives the hub's payment id as its order
  reference, so rows match by that column, or by the vendor's transaction
  id.
- **Columns:** found by common names (`order_id`, `gross_amount`, `fee`,
  `settlement_time`, …). If the hub can't find one, the error says which;
  name it with e.g. `gross_column=Jumlah`.
- **Repeat uploads:** rows already imported are skipped, so uploading a
  report twice, or overlapping reports, never counts money twice.

Then ask what doesn't add up for a period:

```bash
curl -s "localhost:8080/v1/reconciliation?from=2026-11-01&to=2026-12-01" -H "Authorization: Bearer $API_KEY"
```

| Section | Meaning |
|---|---|
| `paid` | Payments paid in the period |
| `settled`, `refunds`, `other` | What the vendors' reports settled: payments, refunds, and fees or adjustments, with gross, fee, tax and net |
| `unsettled` | Paid, but no report row after `grace_days` (default 3). Missing money, or a report not imported yet |
| `unmatched` | Report rows naming no payment of yours |
| `mismatched` | Rows naming a payment but for another amount |

For accounting, `GET /v1/payments/export` and
`GET /v1/settlements/lines/export` return CSV with the same filters as their
listing endpoints.

### Test mode

Integrate without any vendor account. The built-in `test` provider accepts
every method and channel and moves no money; payments stay `pending` until
you decide what the customer does:

```bash
curl -X PUT localhost:8080/v1/gateways/test -H "Authorization: Bearer $API_KEY" \
  -d '{"environment":"sandbox"}'
curl -X POST localhost:8080/v1/payments -H "Authorization: Bearer $API_KEY" \
  -d '{"order_id":"T-1","provider":"test","method":"virtual_account","channel":"bca","amount":75000}'
curl -X POST localhost:8080/v1/payments/$PAYMENT_ID/simulate -H "Authorization: Bearer $API_KEY" \
  -d '{"status":"paid"}'
```

- `status` is `paid`, `failed`, `expired` or `cancelled`; failures take an
  optional `failure_reason`. Events and your webhooks follow exactly as for
  a real payment, and refunds, payment links and recurring charges all work.
- An amount ending in **999** fails at creation as a vendor outage, so you
  can watch routing fail over; one ending in **998** is declined.
- The console's payment page has the same buttons for test payments.
- The test provider only accepts `sandbox` credentials. Set
  `TEST_MODE_ENABLED=false` to remove it from a hub.

### Failure reasons

Failed, expired and cancelled payments carry a `failure_reason`, also in their
webhook:

| `failure_reason` | Meaning |
|---|---|
| `expired` | Not paid before the deadline |
| `cancelled` | Cancelled at the vendor |
| `declined` | Refused by the bank, wallet or customer; also any vendor code the hub doesn't map more precisely |
| `insufficient_balance` | Not enough balance in the wallet or account (Xendit) |
| `fraud_suspected` | Blocked by the vendor's fraud screening (Midtrans) |
| `provider_error` | The vendor failed to process it (Midtrans `failure`) |

## Quick start with Docker

You only need Docker. No vendor account is required: a mock Midtrans and a
fake merchant endpoint run alongside the hub.

```bash
make up
```

```bash
make demo
```

`make up` builds and starts the local stack and waits until it's healthy.
`make demo` then runs the whole flow:

1. Register a merchant and connect Midtrans.
2. Create a VA payment and settle it at the mock.
3. The hub marks the payment paid, and the merchant gets a signed webhook.
4. A partial refund triggers a second webhook.

The demo exits non-zero if any step fails, so it also works as a smoke test.

| Service | URL | Role |
|---|---|---|
| `hub` | http://localhost:8080 | The API. Admin token: `dev-admin-token` |
| `hub` metrics | http://localhost:9090/metrics | Prometheus metrics |
| `postgres` | localhost:5432 (`hub`/`hub`) | Its database |
| `mock-midtrans` | http://localhost:8081 | Fake Midtrans API (`dev/mockmidtrans`) |
| `webhook-sink` | http://localhost:8090/events | Fake merchant endpoint that logs and verifies webhooks (`dev/webhooksink`) |

Drive the flow by hand:

```bash
# Simulate the customer paying (also: expire, cancel, deny).
curl -s -X POST localhost:8081/simulate/<payment_id>/settlement \
  -d '{"notification_url": "http://hub:8080/webhooks/midtrans/<merchant_id>"}'

# What did the merchant receive? Is each signature valid?
curl -s localhost:8090/events

# Make the merchant endpoint fail, to watch retries and dead webhooks.
curl -s -X POST localhost:8090/control -d '{"status": 503}'
```

| Command | Effect |
|---|---|
| `make logs` | Follow hub, mock and sink logs |
| `make ps` | Container status |
| `make down` | Stop the stack and keep its data |
| `make clean` | Stop the stack and delete its data |
| `make demo-local` | Run the demo from the host with `go run` |

- **Changing settings:** every setting has a development default, so no `.env` is needed. Override any of them in your shell or `.env`, for example `HUB_PORT=9080` or `POSTGRES_PORT=5433` if those ports are taken.
- **Real Midtrans sandbox:** set `MIDTRANS_SANDBOX_URL=https://api.sandbox.midtrans.com` and use your own sandbox server key.
- **Development secrets:** the stack uses a fixed encryption key and admin token. Never use them outside your machine.

## Quick start without Docker

Requirements: Go 1.25+, and optionally PostgreSQL.

```bash
cp .env.example .env
```

Fill `ENCRYPTION_KEY` (`openssl rand -base64 32`) and `ADMIN_TOKEN` (`openssl rand -hex 32`) in `.env`, then:

```bash
make db-up
```

```bash
make run
```

Leave `DATABASE_URL` empty to run with in-memory storage instead (no Docker needed). Every setting is listed in `.env.example`.

### Try it

```bash
# 1. Register a merchant (admin). Save api_key and webhook_secret: shown once.
curl -s -X POST localhost:8080/v1/merchants \
  -H "Authorization: Bearer $ADMIN_TOKEN" \
  -d '{"name":"Toko Budi","webhook_url":"https://toko.example/payment-hook"}'

# 2. Merchant connects its own Midtrans sandbox account.
curl -s -X PUT localhost:8080/v1/gateways/midtrans \
  -H "Authorization: Bearer $API_KEY" \
  -d '{"environment":"sandbox","secrets":{"server_key":"SB-Mid-server-..."}}'
#    → response includes "webhook_path": set https://<your-hub><webhook_path>
#      as the Payment Notification URL in the Midtrans dashboard.

# 3. Create a payment.
curl -s -X POST localhost:8080/v1/payments \
  -H "Authorization: Bearer $API_KEY" \
  -d '{
    "order_id": "INV-2026-0001",
    "provider": "midtrans",
    "method": "virtual_account",
    "channel": "bca",
    "amount": 150000,
    "customer": {"name": "Budi", "email": "budi@example.com"},
    "expires_at": "2026-12-01T10:00:00+07:00"
  }'
#    → "action": {"virtual_account_number": "..."}  show this to the customer

# 4. Check status (or wait for your webhook).
curl -s localhost:8080/v1/payments/pay_... -H "Authorization: Bearer $API_KEY"
```

## API

The full reference is an OpenAPI 3.1 document,
[docs/api/openapi.yaml](docs/api/openapi.yaml): every endpoint, field, error
code and the webhook you receive. A running hub serves it too:

- **`/docs`:** browsable reference, e.g. http://localhost:8080/docs
- **`/openapi.yaml`:** the raw document, for Postman, Insomnia or client
  generators such as `openapi-generator`

| Method | Path | Auth | Purpose |
|---|---|---|---|
| GET | `/healthz` | — | Liveness |
| GET | `/docs`, `/openapi.yaml` | — | API reference |
| GET | `/v1/providers` | — | Registered providers |
| POST | `/v1/merchants` | admin token | Register a merchant |
| POST | `/v1/merchants/{id}/api-keys` | admin token | Issue a key for a merchant (`revoke_existing` for a leaked key) |
| GET | `/v1/api-keys` | API key | Your API keys and their status |
| POST | `/v1/api-keys/rotate` | API key | New key, old keys expire after a grace period |
| DELETE | `/v1/api-keys/{id}` | API key | Revoke a key immediately |
| GET | `/v1/routing` | API key | Your routing rules |
| PUT | `/v1/routing` | API key | Replace your routing rules |
| GET | `/v1/providers/health` | API key | Vendor channels with recent failures |
| GET | `/v1/fees` | API key | Your fee schedules |
| PUT, DELETE | `/v1/fees/{provider}` | API key | Enter or remove your fees at a vendor |
| GET | `/v1/fees/report` | API key | Estimated vs settled fees per vendor and method |
| GET | `/v1/settings` | API key | Your settings |
| PATCH | `/v1/settings` | API key | Change settings (`require_idempotency_key`, `brand_color`, `logo_url`) |
| GET | `/v1/gateways` | API key | List connected vendors |
| PUT | `/v1/gateways/{provider}` | API key | Add or replace vendor credentials |
| DELETE | `/v1/gateways/{provider}` | API key | Remove vendor credentials |
| POST | `/v1/payments` | API key | Create a payment |
| GET | `/v1/payments` | API key | Your payments, newest first (filters and paging below) |
| GET | `/v1/payments/{id}` | API key | Get a payment |
| POST | `/v1/payments/{id}/sync` | API key | Pull latest status from the vendor |
| POST | `/v1/payments/{id}/refunds` | API key | Refund (`amount` optional, defaults to full) |
| GET | `/v1/payments/export` | API key | Payments as CSV (same filters as listing) |
| GET | `/v1/customers/payments` | API key | Export a customer's data (`email` or `phone`) |
| POST | `/v1/customers/erase` | API key | Erase a customer's data |
| GET | `/v1/audit-log` | API key | Who changed what |
| GET | `/v1/payment-methods` | API key | Saved payment methods (`customer_ref` filter) |
| GET, DELETE | `/v1/payment-methods/{id}` | API key | One saved method, or revoke it |
| POST | `/v1/payment-methods/{id}/charges` | API key | Charge a saved method (recurring) |
| POST | `/v1/payment-links` | API key | Create a payment link |
| GET | `/v1/payment-links` | API key | Your payment links |
| GET | `/v1/payment-links/{id}` | API key | One payment link |
| POST | `/v1/payment-links/{id}/deactivate` | API key | Stop a link from taking payments |
| GET, POST | `/pay/{id}` | — | Checkout page of a link (for shoppers) |
| GET | `/status/{token}` | — | A payment's status page (for shoppers) |
| POST | `/v1/settlements/imports` | API key | Import a vendor settlement report (CSV body) |
| GET | `/v1/settlements/lines` | API key | Imported settlement lines |
| GET | `/v1/settlements/lines/export` | API key | Settlement lines as CSV |
| GET | `/v1/reconciliation` | API key | Paid vs settled for a period, with problems listed |
| GET | `/v1/webhooks` | API key | Your webhooks, newest first (`status`, `limit`, `cursor`) |
| GET | `/v1/webhooks/{id}` | API key | One webhook, including its exact payload |
| POST | `/v1/webhooks/{id}/replay` | API key | Re-send a dead webhook |
| POST | `/v1/webhooks/replay` | API key | Re-send all your dead webhooks |
| POST | `/webhooks/{provider}/{merchant_id}` | vendor signature | Vendor notifications |

Errors always look like `{"error": {"code": "...", "message": "...", "field": "..."}}`.

### Listing payments

```bash
curl -s "localhost:8080/v1/payments?status=paid&provider=midtrans&created_from=2026-11-01T00:00:00%2B07:00&limit=50" \
  -H "Authorization: Bearer $API_KEY"
#   → {"payments":[{...}, ...], "next_cursor":"pay_..."}   ← pass as ?cursor= for the next page
```

| Parameter | Meaning |
|---|---|
| `status` | `pending`, `paid`, `failed`, `expired`, `cancelled`, `partially_refunded` or `refunded` |
| `provider` | `midtrans`, `xendit`, `doku`, `tripay`, `duitku`, `ipaymu`, `faspay` or `test` |
| `method` | `virtual_account`, `qris`, `ewallet`, `retail_outlet` or `card` |
| `order_id` | Your own order reference (exact match) |
| `created_from`, `created_to` | RFC 3339 times. `from` is inclusive, `to` is exclusive. Encode `+` as `%2B`, or use `Z` |
| `limit` | 1–200, default 50 |
| `cursor` | The `next_cursor` from the previous page. It is absent on the last page |

Filters combine with AND. Pages are cut by `(created_at, id)`, so new payments
arriving while you page through never cause skipped or repeated rows.

### Safe retries with `Idempotency-Key`

`POST /v1/payments` and `POST /v1/payments/{id}/refunds` accept an
`Idempotency-Key` header: any unique string up to 255 printable characters,
such as a UUID. Generate one per operation and reuse it when you retry that
same operation, for example after a timeout.

```bash
curl -s -X POST localhost:8080/v1/payments/pay_.../refunds \
  -H "Authorization: Bearer $API_KEY" \
  -H "Idempotency-Key: 6f1c2a0e-refund-INV-2026-0001" \
  -d '{"amount": 50000, "reason": "customer request"}'
```

| Situation | Response |
|---|---|
| First request with this key | Processed normally |
| Same key and body, first one succeeded | The stored response, with the header `Idempotent-Replayed: true` |
| Same key and body, first one still running | `409 idempotency_in_progress`. Retry shortly |
| Same key, different body or endpoint | `422 idempotency_key_reused` |
| Same key, first one failed (non-2xx) | Processed again, because failures are not stored |

Keys belong to one merchant and are remembered for 24 hours.

To make the header mandatory for your account, so a retry without it is
refused instead of charging or refunding twice:

```bash
curl -s -X PATCH localhost:8080/v1/settings -H "Authorization: Bearer $API_KEY" \
  -d '{"require_idempotency_key": true}'
```

Payment and refund creation then answer `422 invalid_input` (field
`Idempotency-Key`) when the header is missing.

Even without the header, two simultaneous `POST /v1/payments` with the same
`order_id` never both reach the vendor: the second gets `409 conflict` and
can retry shortly, which returns the first one's payment.

### Refunds whose outcome is unknown

If the vendor's answer to a refund is lost (timeout, 5xx), the hub can't
know whether the money went back. It keeps the amount reserved in
`pending_refund_amount`, so it can't be refunded again, and answers
`502 provider_error`. A background job resends the same refund every five
minutes; vendors recognise its id and don't refund twice. Once the vendor
accepts it, the payment becomes `partially_refunded` or `refunded` and your
webhook fires. A refund the vendor rejects on retry stays reserved and is
logged as `refund retry rejected` for you to check in the vendor dashboard.

### Vendor credentials

Step-by-step setup for each provider (keys, webhook URL, sandbox testing,
going live, troubleshooting): [docs/providers](docs/providers/README.md):
[Midtrans](docs/providers/midtrans.md), [Xendit](docs/providers/xendit.md),
[DOKU](docs/providers/doku.md), [Tripay](docs/providers/tripay.md),
[Duitku](docs/providers/duitku.md), [iPaymu](docs/providers/ipaymu.md),
[Faspay](docs/providers/faspay.md).

| Provider | `secrets` keys |
|---|---|
| `midtrans` | `server_key` |
| `xendit` | `secret_key`, `callback_token` |
| `doku` | `client_id`, `secret_key` |
| `tripay` | `api_key`, `private_key`, `merchant_code` |
| `duitku` | `merchant_code`, `api_key` |
| `ipaymu` | `va`, `api_key` |
| `faspay` | `merchant_id`, `merchant_name`, `user_id`, `password` |

### Verifying hub webhooks (merchant side)

Each webhook carries `X-Hub-Signature: t=<unix>,v1=<hex>`. To verify it:

1. Compute `HMAC-SHA256(webhook_secret, t + "." + raw_body)` and compare it with `v1` using a constant-time comparison.
2. Reject any request where `t` is more than about 5 minutes old.

Event body: `{"id","type":"payment.paid","created_at","data":{...payment}}`.
`data` is the payment as it was right after the change.

**Delivery guarantees:**
- **At least once.** The same event can arrive more than once (for example if your endpoint answers slowly), so de-duplicate on `id`. Retries carry the same `id` and body.
- **Retries:** any non-2xx answer or timeout (10 seconds) is retried with exponential backoff: 10s, 20s, 40s and so on, capped at 1 hour. After 12 attempts (about 5 hours) the event is marked dead and kept for inspection in `webhook_outbox`.
- **Ordering is not guaranteed** while retries are happening. Use `data.updated_at` or `created_at` to order events, or re-fetch the payment.
- **No webhook URL:** if your merchant account has no `webhook_url`, events are settled without being sent.

### Inspecting and replaying webhooks

If your endpoint was down long enough for webhooks to die, fix it, then replay them:

```bash
# What died, and why?
curl -s "localhost:8080/v1/webhooks?status=dead" -H "Authorization: Bearer $API_KEY"
#   → {"webhooks":[{"id":"evt_...","type":"payment.paid","payment_id":"pay_...",
#        "status":"dead","attempts":12,"last_error":"merchant webhook answered http 500",...}],
#      "next_cursor":"evt_..."}      ← pass as ?cursor= for the next page

# Re-send one, or all of them at once.
curl -s -X POST localhost:8080/v1/webhooks/evt_.../replay -H "Authorization: Bearer $API_KEY"
curl -s -X POST localhost:8080/v1/webhooks/replay        -H "Authorization: Bearer $API_KEY"   # → {"replayed": 3}
```

- **Filters:** `status` is `pending`, `delivered` or `dead`. Leave it out to list everything. `limit` is 1–200 and defaults to 50.
- **What replay does:** it queues the webhook again within about a second, with a fresh 12 attempts and the **same** event `id` and payload.
- **Only dead webhooks can be replayed.** Anything else gets `409 invalid_state`. A delivered event would carry an id you have already processed.

### Rotating API keys

```bash
# 1. Get a new key. Every other key keeps working for the grace period (default 24h).
curl -s -X POST localhost:8080/v1/api-keys/rotate -H "Authorization: Bearer $OLD_KEY" \
  -d '{"grace_period_seconds": 86400}'
#   → {"api_key":"pgh_...", "key":{...}, "previous_keys_expire_at":"..."}   ← shown once

# 2. Deploy the new key everywhere. Check nothing still uses the old one:
curl -s localhost:8080/v1/api-keys -H "Authorization: Bearer $NEW_KEY"
#   → {"api_keys":[{"id":"key_...","hint":"pgh_…a1b2","status":"expiring",
#                    "expires_at":"...","last_used_at":"...","current":false}, ...]}

# 3. Optionally cut the old key off before the grace period ends.
curl -s -X DELETE localhost:8080/v1/api-keys/key_... -H "Authorization: Bearer $NEW_KEY"
```

- **Grace period:** `grace_period_seconds` is 0 to 604800 (7 days). `0` stops the old keys immediately, including the key that sent the rotate request.
- **Statuses:** `active`, `expiring` (in its grace period), `expired` and `revoked`. `last_used_at` updates at most once a minute.
- **No lockout:** you can't revoke your last usable key (`409 conflict`). Rotate first.
- **Lost or leaked key:** an admin can issue a new key with `POST /v1/merchants/{id}/api-keys`. Send `{"revoke_existing": true}` to cut off every other key at once.

### Rate limits

| Limit | Applies to | Default | Env var |
|---|---|---|---|
| Per merchant | Every authenticated `/v1` request | 600/min | `RATE_LIMIT_MERCHANT_PER_MIN` |
| Per client IP | Every `/v1` request, checked **before** authentication | 1200/min | `RATE_LIMIT_IP_PER_MIN` |
| Admin | `POST /v1/merchants`, per client IP (failed token guesses count) | 10/min | `RATE_LIMIT_ADMIN_PER_MIN` |
| Console sign-in | `/console/login`, two-factor codes and invite acceptance, per client IP | 10/min | `RATE_LIMIT_CONSOLE_SIGNIN_PER_MIN` |

- **Bursts:** about 10 seconds' worth of requests can arrive at once (rate ÷ 6, minimum 5). Set a limit to `0` to disable it.
- **Never limited:** vendor webhooks (`/webhooks/...`), because vendors share IPs across all merchants and throttling them would delay payment updates. Also `/healthz`.
- **Headers:** every limited response carries `RateLimit-Limit`, `RateLimit-Remaining` and `RateLimit-Reset` (seconds until the bucket is full). Over the limit you get `429 rate_limited` with `Retry-After` in seconds.
- **Several instances:** set `REDIS_URL` so all hub instances share the same buckets. Without it each instance counts on its own, so N instances allow up to N times each limit. If Redis goes down, requests are allowed (and a warning is logged) rather than refused.
- **Behind a load balancer:** set `TRUST_PROXY=true` so client IPs are read from `X-Forwarded-For` (the last entry, which your proxy appends). Leave it off otherwise, or clients could forge the header to dodge the limit.

### Logging

Logs are JSON on stdout. Every line written while handling a request carries
its `request_id` (taken from `X-Request-Id`, or generated and returned in that
header) and, once the API key is checked, its `merchant_id`. Grep one ID to
see everything a request did.

Each request ends with one `http request` line:

| Field | Content |
|---|---|
| `method`, `route`, `path` | `route` is the matched pattern, e.g. `GET /v1/payments/{id}` |
| `query` | Query parameters |
| `status`, `bytes`, `duration_ms` | The response |
| `error` | Why the request failed, for any 4xx or 5xx |
| `stack` | For 5xx responses and panics only. A panic's stack starts where it panicked |

The level follows the status: `INFO` below 400, `WARN` for 4xx, `ERROR` for
5xx.

Each call to a vendor logs a `provider call` line with the same
`request_id`: method, host, path, status and duration.

With `LOG_LEVEL=debug`, both line types also include `request_body` and
`response_body`.

Secrets are always redacted: any field or query parameter whose name contains
`key`, `secret`, `token`, `password`, `signature`, `authorization`, `cvv`, `cvn` or
`card_number` is logged as `[REDACTED]`, and headers are never logged.
Customer names, emails and phone numbers are not redacted, so don't run debug
logging in production.

### Web console

The hub serves a web console at `/console/` for people who don't use the
API: shop owners, finance and support staff, and whoever runs the hub.

- **Teams and roles.** Each merchant has a team. Roles: **owner** (everything,
  including the team), **developer** (gateways, API keys, webhooks, routing,
  settings), **finance** (refunds, reconciliation, payment links, fees,
  exports) and **viewer** (read-only, customer details masked). Every page
  calls the same use cases as the API, so a refund from the console follows
  the same rules.
- **Operators** run the hub: they create merchants, issue API keys, invite
  each merchant's first owner and watch provider health and the webhook
  backlog. They can open any merchant read-only, and must turn on two-factor
  sign-in before using the console.
- **Security.** Passwords are hashed with PBKDF2-SHA256 (600,000 rounds).
  Optional TOTP two-factor sign-in, with a QR code for authenticator apps.
  Sessions are server-side, behind an `HttpOnly`, `SameSite=Strict` cookie
  that is `Secure` when `PUBLIC_URL` is https. Every form carries a CSRF
  token and cross-site posts are refused. Pages use no JavaScript and a
  strict Content-Security-Policy. Sign-in attempts are rate limited per IP.
  Every change made in the console is written to the audit log as
  `console:<user id>`.

Bootstrap it with the admin token: create the first operator, then sign in
at `/console/login`.

```bash
curl -X POST localhost:8080/v1/operators -H "Authorization: Bearer $ADMIN_TOKEN" \
  -d '{"email":"ops@example.com","name":"Ops","password":"choose-a-long-password"}'
```

Or invite a merchant's owner directly; the response holds a one-time link,
valid for 7 days, that you send to them (the hub sends no email):

```bash
curl -X POST localhost:8080/v1/merchants/$MERCHANT_ID/console-invites \
  -H "Authorization: Bearer $ADMIN_TOKEN" -d '{"email":"owner@toko.example"}'
```

Set `CONSOLE_ENABLED=false` to turn the console off.

### Metrics

Prometheus metrics are served at `GET /metrics` on `METRICS_ADDR` (default
`:9090`). That's a separate listener, so the public API port never exposes
them; keep 9090 on your internal network. Set `METRICS_ADDR=off` to disable.

| Metric | Labels | Use it for |
|---|---|---|
| `hub_http_requests_total` / `hub_http_request_duration_seconds` | `route` (pattern), `status` | Traffic, error rate, latency per endpoint |
| `hub_provider_requests_total` / `hub_provider_request_duration_seconds` | `provider`, `operation`, `outcome` | Provider outages and slowness |
| `hub_provider_webhooks_total` | `provider`, `outcome` | Notifications received; `invalid_signature` spikes mean misconfigured keys |
| `hub_payments_created_total` | `provider`, `method` | Payment volume |
| `hub_payment_failovers_total` | `failed_provider`, `provider` | Payments moved to another vendor because one failed |
| `hub_provider_circuit_open` | `provider`, `method`, `channel` | 1 while a vendor channel is skipped after repeated failures |
| `hub_payment_events_total` | `provider`, `type` | Status changes (`payment.paid`, `payment.refunded`, …) |
| `hub_webhook_deliveries_total` | `outcome` (`delivered`, `failed`, `dead`) | Merchant webhook health |
| `hub_webhook_outbox_messages` | `state` (`pending`, `dead`) | Backlog size |
| `hub_webhook_outbox_oldest_pending_seconds` | — | **Alert on this:** if it keeps growing, delivery is stuck |
| `hub_rate_limited_requests_total` | `scope` (`ip`, `merchant`, `admin`) | Throttled clients, brute-force attempts |

Standard `go_*` metrics are always exported; `process_*` metrics too, on Linux.

The `outcome` label takes these values:

| Value | Meaning |
|---|---|
| `ok` | Success |
| `provider_error` | The provider answered with an error |
| `rejected` | The hub refused the request before calling the provider |
| `invalid_signature` | A notification's signature didn't verify |
| `ignored` | A valid notification for an event the hub doesn't act on |
| `error` | Any other failure |

Starting alert rules:

| Alert on | Meaning |
|---|---|
| `hub_webhook_outbox_oldest_pending_seconds > 600` | Merchant webhook delivery is stuck |
| `rate(hub_provider_requests_total{outcome="provider_error"}[5m])` rising | A provider is failing |
| `increase(hub_webhook_deliveries_total{outcome="dead"}[1h]) > 0` | Merchants missed events; they can replay them via `/v1/webhooks` |

## Project layout

```
cmd/hub/                 main: config → app.New → Run
internal/
  domain/                entities, value objects, business rules (no dependencies)
  usecase/               application services + ports (interfaces they need)
  gateway/               Gateway port, registry, shared HTTP helper
    midtrans/ xendit/ doku/ tripay/ duitku/ ipaymu/ faspay/   one adapter per vendor
    testgw/              the built-in "test" provider
    gatewaytest/         fake gateway for tests
  storage/
    postgres/            database/sql repositories + migrator
    memory/              in-memory repositories (tests, local dev)
  transport/
    httpapi/             REST handlers, middleware, error mapping
    console/             web console: server-rendered pages, sessions, roles
    csvexport/           CSV rows shared by API and console exports
    dto/                 public JSON shapes (API + outbound webhooks)
  outbox/                transactional outbox: message, store port, retry policy (+ contract test)
  notify/                event encoding, signing, and the dispatcher that delivers the outbox
  metrics/               Prometheus metrics, applied as decorators by app
  idempotency/           Idempotency-Key record + store port (+ contract test)
  platform/              small utilities: id generation, encryption, rate limiting
  config/                environment variables
  app/                   composition root: wires everything
migrations/              SQL files, embedded and applied on startup
dev/                     local testing tools, not part of the product
  mockmidtrans/          fake Midtrans API
  webhooksink/           fake merchant webhook endpoint
  demo/                  end-to-end demo and smoke test
docs/                    architecture and how-to guides
sdk/                     API clients: PHP, Node.js, Go, Python (see sdk/README.md)
plugins/                 WooCommerce gateway and Laravel package
```

Further reading:

- [docs/providers](docs/providers/README.md): setting up Midtrans, Xendit, DOKU, Tripay, Duitku, iPaymu and Faspay
- [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md): layers, the dependency rule, SOLID in this codebase, and request flows
- [docs/ADDING_A_GATEWAY.md](docs/ADDING_A_GATEWAY.md): a step-by-step guide to adding a vendor by hand
- [sdk/README.md](sdk/README.md): client libraries and webhook verification in PHP, Node.js, Go and Python
- [plugins/README.md](plugins/README.md): WooCommerce and Laravel
- [docs/ROADMAP.md](docs/ROADMAP.md): planned work, ordered by the merchant problem each step solves

## Development

```bash
make test        # unit tests
make test-race   # with race detector
make lint        # golangci-lint
make cover       # coverage summary
```

Changing the API? Update [docs/api/openapi.yaml](docs/api/openapi.yaml) in the
same change. `go test ./internal/transport/httpapi/` fails when a route, a
request or response field, or an error code is missing from it.

PostgreSQL and Redis integration tests (start them with `make up`, or only
the databases with `docker compose up -d postgres redis`):

```bash
TEST_DATABASE_URL='postgres://hub:hub@localhost:5432/hub?sslmode=disable' TEST_REDIS_URL='redis://localhost:6379/0' go test ./internal/storage/postgres/ ./internal/platform/ratelimit/redislimit/
```

Checks against the vendors' real sandboxes, skipped for any vendor whose keys
aren't set (see [docs/providers](docs/providers/README.md) for where to find them):

```bash
MIDTRANS_SANDBOX_SERVER_KEY=... XENDIT_SANDBOX_SECRET_KEY=... XENDIT_SANDBOX_CALLBACK_TOKEN=... DOKU_SANDBOX_CLIENT_ID=... DOKU_SANDBOX_SECRET_KEY=... make sandbox-test
```

Each one creates a Rp10,000 BCA virtual account payment in the sandbox and
reads its status back. No real money moves.

## Status and known limitations

This is a solid foundation, not yet production-certified. Before going live:

- **Run `make sandbox-test` with your own sandbox keys.** The adapters follow vendor documentation and are tested against recorded-style responses; the sandbox checks exist but haven't been run against live accounts by the project yet.
- **Xendit refunds** are asynchronous on Xendit's side. The hub marks a refund done once Xendit accepts it.
- **Refund retries depend on vendor idempotency.** Midtrans accepts a resent `refund_key` for 7 days; a refund still unresolved after that needs a manual check. Reservations made before this version have no refund id and also need a manual check.
- **`Idempotency-Key` is optional by default.** A client that retries a refund *without* it can refund again, up to the amount still refundable. Turn on `require_idempotency_key` to prevent that.
- **Midtrans cards** need client-side tokenization (Snap/JS) and are not supported.
- **Provider health is per instance.** Each hub instance learns about outages from its own traffic.
- **Recurring payments use Xendit only,** and its reusable-method flow hasn't been run against a live sandbox yet (`make sandbox-test` covers one-off payments).
- **Settlement reports are uploaded, not fetched.** Column names are detected from common headers; vendor-specific presets and automatic download through vendor reporting APIs aren't built yet.

See [docs/ROADMAP.md](docs/ROADMAP.md) for what comes next.
