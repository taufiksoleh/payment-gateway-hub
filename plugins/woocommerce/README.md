# Payment Gateway Hub for WooCommerce

Accept virtual accounts, QRIS, e-wallets and retail outlets in a WooCommerce
shop through your Payment Gateway Hub. PHP 8.1+; the PHP SDK is bundled, so
no Composer is needed.

## Install

1. Zip the `payment-gateway-hub` directory and upload it under
   **Plugins → Add New → Upload Plugin**, then activate it.
2. **WooCommerce → Settings → Payments → Payment Gateway Hub**: enter the hub
   URL, your merchant API key and webhook secret, and the channels to offer
   (`method/channel|Label`, one per line).
3. In the hub (console **Settings**, or `PATCH /v1/settings`), set your
   webhook URL to `https://your-shop.example/?wc-api=payment_gateway_hub`.

The shop's currency must be IDR.

## How it works

- Works with both the block checkout (WooCommerce's default) and the
  classic `[woocommerce_checkout]` shortcode, and with HPOS order storage.
- At checkout the customer picks a channel; the plugin creates a hub payment
  with order id `WC-<order id>-<channel hash>` and sends the customer to the
  hub's status page (VA number, QRIS code), or to the e-wallet's page. The
  order waits **on hold**.
- `payment.paid` completes the order, after checking the amount against the
  order total (a mismatch stays on hold with a note). `payment.expired`,
  `failed` and `cancelled` fail the order, but only for its latest payment,
  so a channel the customer abandoned can't fail an order paid another way.
- Refunds made in WooCommerce are sent to the hub with an idempotency key.
- Set **Provider** to `test` to try everything with the hub's
  [test mode](../../README.md#test-mode) before going live.

## Status

Tested with WooCommerce stand-ins and against a running hub
(`php tests/run.php`, in CI), and by hand in WordPress 6 with WooCommerce
11.3 (PHP 8.3): block and classic checkout, the paid and expired webhooks,
and a partial refund. Please report problems.
