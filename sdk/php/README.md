# Payment Gateway Hub: PHP SDK

PHP 8.1+, with the curl and json extensions; no other dependencies.

```php
use PaymentGatewayHub\Client;
use PaymentGatewayHub\HubException;
use PaymentGatewayHub\Webhook;

$hub = new Client('https://pay.example.com', getenv('HUB_API_KEY'));

try {
    $payment = $hub->createPayment([
        'order_id' => 'INV-1',
        'method' => 'virtual_account',
        'channel' => 'bca',
        'amount' => 75000,
        'customer' => ['name' => 'Budi', 'email' => 'budi@example.com'],
    ], idempotencyKey: 'INV-1');
} catch (HubException $e) {
    // $e->status, $e->errorCode, $e->field, $e->requestId
}

$hub->refundPayment($payment['id'], 25000, 'damaged', idempotencyKey: 'INV-1-refund-1');
$hub->listPayments(['status' => 'paid', 'limit' => 50]);

// Webhook endpoint
$event = Webhook::verify(file_get_contents('php://input'), $_SERVER['HTTP_X_HUB_SIGNATURE'] ?? null, getenv('HUB_WEBHOOK_SECRET'));
```

Other methods: `getPayment`, `syncPayment`, `simulatePayment` (test mode),
`paymentEvents`, `createPaymentLink`, `getPaymentLink`,
`deactivatePaymentLink`, `listWebhooks`, `replayWebhook`, and `request` for
any other endpoint. Tests: `php tests/run.php`.
