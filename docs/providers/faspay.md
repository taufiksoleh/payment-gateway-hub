# Faspay setup

The hub uses **Faspay Debit**'s JSON API. Virtual accounts return
`action.virtual_account_number` (Faspay's `trx_id`), and every payment has
Faspay's payment page as `action.redirect_url`. QRIS, e-wallets and retail
outlets are paid on that page.

| | |
|---|---|
| Secrets | `merchant_id`, `merchant_name`, `user_id`, `password` |
| Sandbox API | `https://debit-sandbox.faspay.co.id` |
| Production API | `https://web.faspay.co.id` (the host Faspay's client libraries use; Faspay confirms it when it activates you). Set `FASPAY_PRODUCTION_URL` on the hub only if Faspay gives you another |
| Signatures | `sha1(md5(user_id + password + bill_no))`, as Faspay specifies |
| Webhook verification | `signature` field: `sha1(md5(user_id + password + bill_no + payment_status_code))`, plus a matching `merchant_id` |
| Refunds via the hub | Not supported; Faspay Debit has no refund API |
| Customer email and phone | Required |

> **Status:** built from [Faspay's documentation](https://docs.faspay.co.id/merchant-integration/api-reference-1/debit-transaction)
> (its signature example is a unit test) and tested against recorded
> responses; not yet run against the live sandbox. Run `make sandbox-test`
> with your keys and report problems.

## 1. Get the keys

Faspay's integration team issues the **merchant ID**, **merchant name**,
**user ID** and **password** for sandbox, and new ones for production. Send
`merchant_name` exactly as Faspay registered it.

## 2. Connect them to your merchant

```bash
curl -s -X PUT https://<hub>/v1/gateways/faspay \
  -H "Authorization: Bearer $API_KEY" \
  -d '{"environment": "sandbox", "secrets": {"merchant_id": "31000", "merchant_name": "Toko Budi", "user_id": "bot31000", "password": "..."}}'
```

## 3. Notification URL

Faspay sends payment notifications to the URL registered for your merchant
on its side; the API has no per-payment URL. Ask Faspay to set it to
`https://<hub>/webhooks/faspay/<merchant_id>` (the `webhook_path` the hub
returned in step 2). The hub answers each notification with the
acknowledgement Faspay expects (`response_code` `00`); without it Faspay
sends the notification again.

## Channels

| Hub | Faspay channel code |
|---|---|
| `virtual_account` bca, bni, bri, mandiri, permata, cimb, bsi | `702`, `801`, `800`, `802`, `402`, `825`, `723` |
| `qris` qris | `711` (ShopeePay QRIS) |
| `ewallet` ovo, dana, shopeepay, linkaja | `812`, `819`, `713`, `716` |
| `retail_outlet` indomaret, alfamart | `706`, `707` |

The channel must be active on your Faspay merchant. Amounts are sent with
two implied decimals (Rp10,000 is `1000000`), and expiry follows the
payment's `expires_at`, capped at 30 days.

## Statuses

| Faspay `payment_status_code` | Hub |
|---|---|
| 2 | `paid` |
| 3 | `failed` |
| 7 | `expired` |
| 8 | `cancelled` |
| 0, 1, 4, 5, 9 | `pending` (the notification is acknowledged and ignored) |

With a wrong `merchant_id`, `user_id` or `password`, Faspay answers with an
empty body. The hub reports that as `502 provider_error` with HTTP 401
inside, like other vendors' credential errors.

Faspay's `response_code` 66 and 96 mean its system had a problem; the hub
reports the payment's outcome as unknown (`502`) rather than failed, so a
retry with the same idempotency key is safe.
