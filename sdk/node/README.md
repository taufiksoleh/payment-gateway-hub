# Payment Gateway Hub: Node.js SDK

Node 18+, ES modules, TypeScript types included, no dependencies.

```js
import { Hub, HubError, verifyWebhook } from 'payment-gateway-hub';

const hub = new Hub('https://pay.example.com', process.env.HUB_API_KEY);

const payment = await hub.payments.create(
  { order_id: 'INV-1', method: 'virtual_account', channel: 'bca', amount: 75000 },
  { idempotencyKey: 'INV-1' },
);
await hub.payments.refund(payment.id, { amount: 25000, reason: 'damaged' }, { idempotencyKey: 'INV-1-refund-1' });

try {
  await hub.payments.get('pay_missing');
} catch (e) {
  if (e instanceof HubError) console.log(e.status, e.code, e.requestId);
}

// Webhooks: pass the raw body, not parsed JSON.
const event = verifyWebhook(rawBody, req.headers['x-hub-signature'], process.env.HUB_WEBHOOK_SECRET);
```

Also: `payments.list/sync/simulate/events`, `paymentLinks.create/get/list/deactivate`,
`webhooks.list/get/replay`, and `request(method, path, body)`. Tests: `node --test`.
