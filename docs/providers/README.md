# Setting up payment providers

Every merchant connects **their own** account at each provider. The hub
stores the keys encrypted and calls the provider on the merchant's behalf.
Money settles directly from the provider to the merchant's account; it never
passes through the hub.

Setup guides:

- [Midtrans](midtrans.md)
- [Xendit](xendit.md)
- [DOKU](doku.md)
- [Tripay](tripay.md)
- [Duitku](duitku.md)
- [iPaymu](ipaymu.md)
- [Faspay](faspay.md)

## At a glance

| | Midtrans | Xendit | DOKU | Tripay | Duitku | iPaymu | Faspay |
|---|---|---|---|---|---|---|---|
| Secrets the hub needs | `server_key` | `secret_key`, `callback_token` | `client_id`, `secret_key` | `api_key`, `private_key`, `merchant_code` | `merchant_code`, `api_key` | `va`, `api_key` | `merchant_id`, `merchant_name`, `user_id`, `password` |
| Sandbox vs production | Separate keys and URLs | One URL; the key decides test or live | Separate keys and URLs | Separate keys and URLs | Separate projects and URLs | Separate keys and URLs | Separate keys and URLs |
| How the customer pays | Account number, QR string, deep link or payment code from the API | Same as Midtrans | Always a hosted DOKU page (`redirect_url`) | Pay code or QR string, plus Tripay's checkout page | VA number or QR string, plus Duitku's payment page | VA number, payment code or QR string | VA number, plus Faspay's payment page for other channels |
| Webhook verification | SHA-512 `signature_key` in the body | `x-callback-token` header | HMAC-SHA256 `Signature` header covering the path | HMAC-SHA256 `X-Callback-Signature` header over the body | HMAC-SHA256 `signature` form field | HMAC-SHA256 keyed with the VA, `signature` field or `X-Signature` header | SHA-1/MD5 `signature` field |
| Notification URL | Dashboard | Dashboard | Dashboard | Sent with each payment | Sent with each payment | Sent with each payment | Registered by Faspay |
| Refunds through the hub | Cards, GoPay, ShopeePay, QRIS | E-wallets, QRIS | Not supported; use the DOKU dashboard | Not supported | Not supported | Not supported | Not supported |

Supported channels per provider are listed in the main [README](../../README.md#supported-channels).

## The steps are the same for every provider

1. **Get sandbox keys** at the provider (see its guide).
2. **Connect them to your merchant** in the hub:

   ```bash
   curl -s -X PUT https://<hub>/v1/gateways/<provider> \
     -H "Authorization: Bearer $API_KEY" \
     -d '{"environment": "sandbox", "secrets": { ... }}'
   ```

   The hub checks that every required secret is present. It does not call
   the provider at this point, so a wrong key only shows up on the first
   payment.

   The response includes `webhook_path`, for example
   `/webhooks/midtrans/mch_123`.
3. **Set the provider's notification URL** to `https://<hub><webhook_path>`.
   Tripay, Duitku and iPaymu skip this step: the hub sends the URL with every
   payment, built from `PUBLIC_URL`, which must be reachable from the
   internet. Faspay has no per-payment URL: ask Faspay to register
   `https://<hub><webhook_path>` for your merchant.
   Without it, payments stay `pending` until you call
   `POST /v1/payments/{id}/sync`.
4. **Create a test payment** through the hub and pay it with the provider's
   sandbox simulator. The payment should turn `paid`, and your merchant
   webhook should fire.
5. **Go live:** repeat steps 2 and 3 with `"environment": "production"`,
   production keys and the production notification URL.

## Testing a real sandbox from your laptop

Providers must reach the hub over the internet to deliver notifications.
For local testing, expose the hub with a tunnel such as
[cloudflared](https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/do-more-with-tunnels/trycloudflare/),
[ngrok](https://ngrok.com) or [localhost.run](https://localhost.run), and use
the tunnel URL as `<hub>` in step 3:

```bash
make up                                   # local stack on :8080
cloudflared tunnel --url http://localhost:8080
```

The Docker stack sends Midtrans calls to the bundled mock by default. To use
the real Midtrans sandbox instead:

```bash
MIDTRANS_SANDBOX_URL=https://api.sandbox.midtrans.com make up
```

Xendit and DOKU already talk to their real sandboxes in the Docker stack.

## Checking the adapters against your sandbox

`make sandbox-test` calls each vendor's real sandbox directly, without the
hub server or a tunnel: it creates a Rp10,000 BCA virtual account payment
and reads its status back. Put your sandbox keys in `.env` (it's git-ignored)
or the environment; vendors without keys are skipped.

| Variable | Where it comes from |
|---|---|
| `MIDTRANS_SANDBOX_SERVER_KEY` | Midtrans sandbox dashboard → Settings → Access Keys |
| `XENDIT_SANDBOX_SECRET_KEY`, `XENDIT_SANDBOX_CALLBACK_TOKEN` | Xendit test mode → Settings → API Keys / Webhooks |
| `DOKU_SANDBOX_CLIENT_ID`, `DOKU_SANDBOX_SECRET_KEY` | DOKU sandbox dashboard → Integration → Credentials |
| `TRIPAY_SANDBOX_API_KEY`, `TRIPAY_SANDBOX_PRIVATE_KEY`, `TRIPAY_SANDBOX_MERCHANT_CODE` | Tripay → Simulator → Merchant |
| `DUITKU_SANDBOX_MERCHANT_CODE`, `DUITKU_SANDBOX_API_KEY` | sandbox.duitku.com → your project |
| `IPAYMU_SANDBOX_VA`, `IPAYMU_SANDBOX_API_KEY` | sandbox.ipaymu.com → Integration |
| `FASPAY_SANDBOX_MERCHANT_ID`, `FASPAY_SANDBOX_MERCHANT_NAME`, `FASPAY_SANDBOX_USER_ID`, `FASPAY_SANDBOX_PASSWORD` | Faspay's integration team |

A failure prints the vendor's own error message, which shows exactly which
field the adapter gets wrong.

## When something goes wrong

The hub's error codes point at the cause:

| What you see | Likely cause | Fix |
|---|---|---|
| `422 invalid_input`, field `secrets.<name>` when saving credentials | A required secret is missing | Send every secret listed for the provider |
| `422 invalid_input`, field `provider`: "no … credentials configured" | The merchant hasn't connected this provider | `PUT /v1/gateways/<provider>` first |
| `422 unsupported`: "… does not support method/channel" | The provider doesn't offer that channel through the hub | Choose another provider or channel (see the channel table) |
| `502 provider_error` with HTTP 401 inside | Wrong key, or sandbox keys saved as `production` (or the reverse) | Re-save the credentials with the right keys and environment |
| `502 provider_error` with another message | The provider rejected the request | Read the provider's message; it's passed through as is |
| The provider dashboard shows webhook deliveries failing with **401** | The webhook secret doesn't match, or the URL points at another merchant | Check the secret and the merchant id in the notification URL |
| Webhook deliveries failing with **404** | The notification is for a payment the hub didn't create, such as a dashboard test | Expected for those; real payments created through the hub are matched |
| Payment stays `pending` after paying | The notification URL isn't set or isn't reachable | Fix the URL; meanwhile `POST /v1/payments/{id}/sync` pulls the status |

> **Status:** the adapters follow each provider's documentation and are
> tested against recorded responses. Each one's create and status calls
> have reached the live sandboxes with invalid keys and got a clean
> credentials error back, so hosts and paths are right. DOKU has also passed
> `make sandbox-test` with a real sandbox account; the other six haven't been
> run with real accounts yet. If a real sandbox rejects a field, please open
> an issue with the provider's error message.
