# Payment Gateway Hub for Laravel

A configured client, a facade, and a webhook route that verifies signatures
and dispatches an event. Laravel 10, 11 or 12; PHP 8.1+.

```bash
composer require payment-gateway-hub/laravel
php artisan vendor:publish --tag=hub-config   # optional
```

`.env`:

```
HUB_URL=https://pay.example.com
HUB_API_KEY=...
HUB_WEBHOOK_SECRET=...
```

Set your merchant's webhook URL in the hub to `https://your-app.example/hub/webhook`
(change it with `HUB_WEBHOOK_PATH`). The route is outside the `web` group, so
no CSRF token is needed; the signature check replaces it.

```php
use PaymentGatewayHub\Laravel\Facades\Hub;
use PaymentGatewayHub\Laravel\Events\HubWebhookReceived;

$payment = Hub::createPayment([
    'order_id' => $order->number, 'method' => 'qris', 'channel' => 'qris', 'amount' => $order->total,
], idempotencyKey: $order->number);

// In a listener
Event::listen(function (HubWebhookReceived $e) {
    if ($e->type() === 'payment.paid') {
        Order::where('number', $e->payment()['order_id'])->first()?->markPaid();
    }
});
```

Listeners run before the hub gets its answer; if one throws, the hub retries
the webhook later, so make listeners safe to run twice (use `$e->id()`).

Tests: `composer install && vendor/bin/phpunit`.
