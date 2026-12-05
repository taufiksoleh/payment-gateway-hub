# SDKs

Clients for the hub's API in four languages. Each one:

- creates, lists, refunds, syncs and (in test mode) simulates payments, and
  manages payment links and webhooks;
- sends an `Idempotency-Key` when you pass one, so retries never charge or
  refund twice;
- raises one error type carrying the hub's `code`, `message`, `field` and
  `X-Request-Id`;
- verifies the hub's webhook signatures (`X-Hub-Signature`), with a
  5-minute tolerance against replays;
- has no dependencies beyond the language's standard library.

| Language | Directory | Install |
|---|---|---|
| PHP 8.1+ | [php](php) | `composer require payment-gateway-hub/sdk` (from this directory until published) |
| Node.js 18+ | [node](node) | `npm install ./sdk/node` |
| Go 1.22+ | [go](go) | `go get github.com/taufiksoleh/payment-gateway-hub/sdk/go` |
| Python 3.9+ | [python](python) | `pip install ./sdk/python` |

Every SDK is tested in CI against the shared signature vectors in
[testdata/webhook-vectors.json](testdata/webhook-vectors.json), which a hub
test also checks against the real signer, and against a running hub using
[test mode](../README.md#test-mode). Run them locally with `make sdk-test`.

For WooCommerce and Laravel, see [plugins](../plugins).

## The same flow in each language

Create a payment, then handle the webhook that says it was paid.

**PHP**

```php
$hub = new PaymentGatewayHub\Client('https://pay.example.com', getenv('HUB_API_KEY'));
$payment = $hub->createPayment([
    'order_id' => 'INV-1', 'method' => 'virtual_account', 'channel' => 'bca', 'amount' => 75000,
], idempotencyKey: 'INV-1');
// Show $payment['action']['virtual_account_number'], or redirect to $payment['status_url'].

$event = PaymentGatewayHub\Webhook::verify(file_get_contents('php://input'), $_SERVER['HTTP_X_HUB_SIGNATURE'] ?? null, getenv('HUB_WEBHOOK_SECRET'));
if ($event['type'] === 'payment.paid') { /* fulfil $event['data']['order_id'] */ }
```

**Node.js**

```js
import { Hub, verifyWebhook } from 'payment-gateway-hub';
const hub = new Hub('https://pay.example.com', process.env.HUB_API_KEY);
const payment = await hub.payments.create(
  { order_id: 'INV-1', method: 'qris', channel: 'qris', amount: 75000 },
  { idempotencyKey: 'INV-1' },
);

// Express: keep the raw body for verification.
app.post('/hub/webhook', express.raw({ type: 'application/json' }), (req, res) => {
  const event = verifyWebhook(req.body, req.get('x-hub-signature'), process.env.HUB_WEBHOOK_SECRET);
  res.sendStatus(204);
});
```

**Go**

```go
c := hub.New("https://pay.example.com", os.Getenv("HUB_API_KEY"))
p, err := c.CreatePayment(ctx, hub.CreatePayment{
	OrderID: "INV-1", Method: "ewallet", Channel: "ovo", Amount: 75000,
}, hub.IdempotencyKey("INV-1"))

body, _ := io.ReadAll(r.Body)
event, err := hub.VerifyWebhook(body, r.Header.Get(hub.SignatureHeader), os.Getenv("HUB_WEBHOOK_SECRET"))
```

**Python**

```python
from payment_gateway_hub import Hub, verify_webhook
hub = Hub("https://pay.example.com", os.environ["HUB_API_KEY"])
payment = hub.payments.create(
    {"order_id": "INV-1", "method": "retail_outlet", "channel": "alfamart", "amount": 75000},
    idempotency_key="INV-1",
)

event = verify_webhook(request.get_data(), request.headers.get("X-Hub-Signature"), os.environ["HUB_WEBHOOK_SECRET"])
```

Webhooks can arrive more than once: de-duplicate on `event["id"]`.
