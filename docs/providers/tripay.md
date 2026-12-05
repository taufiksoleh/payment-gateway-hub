# Tripay setup

The hub uses Tripay **closed payments**: a fixed amount, paid once. Virtual
accounts and retail outlets return a pay code (`action.virtual_account_number`
or `action.payment_code`), QRIS returns `action.qr_string` and
`action.qr_image_url`, and every payment also has Tripay's checkout page as
`action.redirect_url`. E-wallets are paid on that page.

| | |
|---|---|
| Secrets | `api_key`, `private_key`, `merchant_code` |
| Sandbox API | `https://tripay.co.id/api-sandbox` |
| Production API | `https://tripay.co.id/api` |
| Webhook verification | HMAC-SHA256 of the raw body with the private key, in the `X-Callback-Signature` header |
| Refunds via the hub | Not supported; Tripay has no refund API |
| Customer email | Required |

> **Status:** built from [Tripay's documentation](https://tripay.co.id/developer)
> and tested against recorded responses; not yet run against the live
> sandbox. Run `make sandbox-test` with your keys and report problems.

## 1. Get the keys

Sandbox: Tripay member area → **Simulator → Merchant**. Production: **Merchant
→ (your store) → API & Callback**. Copy the **API Key**, **Private Key** and
**Merchant Code**.

## 2. Connect them to your merchant

```bash
curl -s -X PUT https://<hub>/v1/gateways/tripay \
  -H "Authorization: Bearer $API_KEY" \
  -d '{"environment": "sandbox", "secrets": {
        "api_key": "DEV-...", "private_key": "...", "merchant_code": "T0001"}}'
```

## 3. Callback URL

Nothing to set: the hub sends `callback_url` with every payment,
`PUBLIC_URL` + `/webhooks/tripay/<merchant_id>`. `PUBLIC_URL` must be
reachable from the internet (use a tunnel when testing locally). If your
firewall allow-lists callers, Tripay calls from `95.111.200.230`.

Test callbacks from the sandbox with **Simulator → Callback** in the Tripay
member area, using a payment created through the hub.

## Channels

| Hub | Tripay code |
|---|---|
| `virtual_account` bca, bni, bri, mandiri, permata, cimb, bsi | `BCAVA`, `BNIVA`, `BRIVA`, `MANDIRIVA`, `PERMATAVA`, `CIMBVA`, `BSIVA` |
| `qris` qris | `QRIS` |
| `ewallet` ovo, dana, shopeepay | `OVO`, `DANA`, `SHOPEEPAY` |
| `retail_outlet` alfamart, indomaret | `ALFAMART`, `INDOMARET` |

Each channel has its own minimum and maximum amount and expiry window (for
example QRIS: Rp1,000 to Rp5,000,000, 10 to 60 minutes); Tripay rejects a
payment outside them with a message the hub passes on as `502
provider_error`. See the channel list in your Tripay dashboard.

## Statuses

| Tripay | Hub |
|---|---|
| `UNPAID` | `pending` |
| `PAID` | `paid` |
| `EXPIRED` | `expired` |
| `FAILED` | `failed` |
| `REFUND` | `refunded` (refunded in the Tripay dashboard) |
