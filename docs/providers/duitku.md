# Duitku setup

The hub uses Duitku's **v2 inquiry** API. Virtual accounts return
`action.virtual_account_number`, retail outlets `action.payment_code`, QRIS
`action.qr_string`, and every payment also has Duitku's payment page as
`action.redirect_url` (and `action.deep_link_url` when Duitku returns an app
link). E-wallets and cards are paid on that page.

| | |
|---|---|
| Secrets | `merchant_code`, `api_key` |
| Sandbox API | `https://sandbox.duitku.com/webapi/api/merchant` |
| Production API | `https://passport.duitku.com/webapi/api/merchant` |
| Signatures | HMAC-SHA256 with the API key, signature version 2 (Duitku retired MD5 and plain SHA-256 in April 2026) |
| Webhook verification | `signature` form field over merchantCode, amount, merchantOrderId, reference, paymentCode, resultCode and publisherOrderId |
| Refunds via the hub | Not supported; Duitku has no refund API |
| Customer email | Required |

> **Status:** built from [Duitku's documentation](https://docs.duitku.com/api/en/)
> and tested against recorded responses; not yet run against the live
> sandbox. Run `make sandbox-test` with your keys and report problems.

## 1. Get the keys

Create a project at `sandbox.duitku.com` (production: `passport.duitku.com`).
Each project has a **Merchant Code** and an **API Key**.

## 2. Connect them to your merchant

```bash
curl -s -X PUT https://<hub>/v1/gateways/duitku \
  -H "Authorization: Bearer $API_KEY" \
  -d '{"environment": "sandbox", "secrets": {"merchant_code": "D0001", "api_key": "..."}}'
```

## 3. Callback URL

Nothing to set: the hub sends `callbackUrl` with every payment,
`PUBLIC_URL` + `/webhooks/duitku/<merchant_id>`, and the payment's status
page as `returnUrl`. `PUBLIC_URL` must be reachable from the internet on port
80 or 443. Duitku's sending addresses for allow-lists are in its docs.

## Channels

| Hub | Duitku code |
|---|---|
| `virtual_account` bca, mandiri, bni, bri, cimb, permata, bsi | `BC`, `M2`, `I1`, `BR`, `B1`, `BT`, `BV` |
| `qris` qris | `SP` (QRIS by ShopeePay) |
| `ewallet` ovo, shopeepay, dana, linkaja | `OV`, `SA`, `DA`, `LA` |
| `retail_outlet` alfamart, indomaret | `FT` (Pegadaian, Alfamart, Pos), `IR` |
| `card` card | `VC` |

The channel must be active on your Duitku project. Expiry follows the
payment's `expires_at`, capped at the channel's maximum (60 minutes for QRIS
and ShopeePay, 24 hours for OVO, DANA and LinkAja).

## Statuses

| Duitku | Hub |
|---|---|
| Callback `resultCode` 00 | `paid` |
| Callback `resultCode` 01 | `failed` |
| Status check `statusCode` 01 | `pending` |
| Status check `statusCode` 02 (failed or expired; Duitku doesn't say which) | `failed` |

Duitku rate limits its status check and blocks heavy callers for an hour, so
use `POST /v1/payments/{id}/sync` sparingly; callbacks are the normal path.
