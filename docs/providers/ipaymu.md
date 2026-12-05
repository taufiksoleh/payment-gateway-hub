# iPaymu setup

The hub uses iPaymu's **API v2 direct payment**. Virtual accounts return
`action.virtual_account_number`, retail outlets `action.payment_code` and
QRIS `action.qr_string` (plus `action.qr_image_url` when iPaymu sends one).

| | |
|---|---|
| Secrets | `va` (your iPaymu account number), `api_key` |
| Sandbox API | `https://sandbox.ipaymu.com` |
| Production API | `https://my.ipaymu.com` |
| Request signature | `signature` header: HMAC-SHA256 with the API key over `POST:<va>:<sha256 of the body>:<api_key>`, with `va` and `timestamp` headers |
| Webhook verification | HMAC-SHA256 keyed with the VA over the other callback fields, sorted by name and JSON-encoded as PHP does; read from the `signature` field or the `X-Signature` header |
| Refunds via the hub | Not supported; iPaymu has no refund API |
| Customer email and phone | Required |
| Fees | Charged to the merchant (`feeDirection: MERCHANT`), so the customer pays the payment's amount |

> **Status:** built from [iPaymu's documentation](https://ipaymu.com/en/api-documentation/)
> and tested against recorded responses; not yet run against the live
> sandbox. Run `make sandbox-test` with your keys and report problems.

## 1. Get the keys

Sign up at `sandbox.ipaymu.com` (production: `my.ipaymu.com`). The
**Integration** menu shows your **VA** and **API Key**. Sandbox and
production have different ones.

## 2. Connect them to your merchant

```bash
curl -s -X PUT https://<hub>/v1/gateways/ipaymu \
  -H "Authorization: Bearer $API_KEY" \
  -d '{"environment": "sandbox", "secrets": {"va": "0000001234567890", "api_key": "..."}}'
```

## 3. Notify URL

Nothing to set per payment: the hub sends `notifyUrl` with every payment,
`PUBLIC_URL` + `/webhooks/ipaymu/<merchant_id>`. `PUBLIC_URL` must be
reachable from the internet. In production iPaymu only accepts notify URLs
on domains you have registered and activated in its dashboard, so register
the hub's domain there before going live.

## Channels

| Hub | iPaymu `paymentMethod` / `paymentChannel` |
|---|---|
| `virtual_account` bca, bni, bri, mandiri, permata, cimb, bsi | `va` / `bca`, `bni`, `bri`, `mandiri`, `permata`, `cimb`, `bsi` |
| `qris` qris | `qris` / `mpm` |
| `retail_outlet` alfamart, indomaret | `cstore` / `alfamart`, `indomaret` |

Expiry follows the payment's `expires_at`, rounded up to whole hours and
capped per channel: 2 hours for BRI, 3 hours for BSI. BCA, QRIS and Alfamart
don't accept an expiry, so iPaymu's default applies.

## Statuses

| iPaymu | Hub |
|---|---|
| `status_code` 1 (callback); `Status` 1, 6 or 7 (status check) | `paid` |
| `status_code` / `Status` -2 | `expired` |
| `status_code` 0 and anything else | `pending` (the callback is acknowledged and ignored) |
