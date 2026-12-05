import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { createServer } from 'node:http';
import { Hub, HubError, InvalidSignatureError, verifyWebhook } from '../index.js';

const vectors = JSON.parse(readFileSync(new URL('../../testdata/webhook-vectors.json', import.meta.url)));

test('webhook vectors', () => {
  for (const c of vectors.cases) {
    const verify = () => verifyWebhook(vectors.body, c.header, vectors.secret, { toleranceSeconds: vectors.tolerance_seconds, now: c.now });
    if (c.valid) {
      const e = verify();
      assert.equal(e.id, 'evt_1', c.name);
      assert.equal(e.type, 'payment.paid', c.name);
    } else {
      assert.throws(verify, InvalidSignatureError, c.name);
    }
  }
  assert.throws(() => verifyWebhook(Buffer.from(vectors.body), vectors.header, 'wrong', { now: vectors.timestamp }), InvalidSignatureError);
  assert.equal(verifyWebhook(Buffer.from(vectors.body), vectors.header, vectors.secret, { now: vectors.timestamp }).id, 'evt_1');
});

function fakeHub(handler) {
  return new Promise((resolve) => {
    const seen = [];
    const srv = createServer((req, res) => {
      let body = '';
      req.on('data', (c) => (body += c));
      req.on('end', () => {
        seen.push({ method: req.method, url: req.url, headers: req.headers, body });
        handler(req, res);
      });
    });
    srv.listen(0, '127.0.0.1', () => resolve({ srv, seen, url: `http://127.0.0.1:${srv.address().port}` }));
  });
}

test('client requests and errors', async () => {
  const { srv, seen, url } = await fakeHub((req, res) => {
    res.setHeader('Content-Type', 'application/json');
    if (req.url === '/v1/payments' && req.method === 'POST') {
      res.statusCode = 201;
      res.end('{"id":"pay_1","status":"pending","action":{}}');
    } else if (req.url.startsWith('/v1/payments?')) {
      res.end('{"payments":[],"next_cursor":""}');
    } else {
      res.statusCode = 422;
      res.setHeader('X-Request-Id', 'req_1');
      res.end('{"error":{"code":"invalid_input","message":"amount: must be positive","field":"amount"}}');
    }
  });
  try {
    const hub = new Hub(url + '/', 'key_1');
    const p = await hub.payments.create({ order_id: 'INV-1', method: 'qris', channel: 'qris', amount: 1000 }, { idempotencyKey: 'INV-1' });
    assert.equal(p.id, 'pay_1');
    assert.equal(seen[0].headers.authorization, 'Bearer key_1');
    assert.equal(seen[0].headers['idempotency-key'], 'INV-1');
    assert.deepEqual(JSON.parse(seen[0].body), { order_id: 'INV-1', method: 'qris', channel: 'qris', amount: 1000 });

    await hub.payments.list({ status: 'paid', limit: 5, cursor: undefined });
    assert.equal(seen[1].url, '/v1/payments?status=paid&limit=5');

    await assert.rejects(hub.payments.refund('pay/1', { amount: -1 }), (e) => {
      assert.ok(e instanceof HubError);
      assert.equal(e.status, 422);
      assert.equal(e.code, 'invalid_input');
      assert.equal(e.field, 'amount');
      assert.equal(e.requestId, 'req_1');
      return true;
    });
    assert.equal(seen[2].url, '/v1/payments/pay%2F1/refunds');
  } finally {
    srv.close();
  }
});

// Runs the test-mode flow against a real hub when HUB_URL and
// HUB_ADMIN_TOKEN are set (CI starts one).
test('against a real hub', { skip: !process.env.HUB_URL || !process.env.HUB_ADMIN_TOKEN }, async () => {
  const base = process.env.HUB_URL;
  const admin = new Hub(base, process.env.HUB_ADMIN_TOKEN);
  const merchant = await admin.request('POST', '/v1/merchants', { name: 'Node SDK test' });
  const hub = new Hub(base, merchant.api_key);
  await hub.request('PUT', '/v1/gateways/test', { environment: 'sandbox' });

  const order = `NODE-${Date.now()}`;
  let p = await hub.payments.create({ order_id: order, provider: 'test', method: 'qris', channel: 'qris', amount: 50000 }, { idempotencyKey: order });
  assert.equal(p.status, 'pending');
  assert.ok(p.action.qr_string);
  p = await hub.payments.simulate(p.id, 'paid');
  assert.equal(p.status, 'paid');
  p = await hub.payments.refund(p.id, { amount: 10000 }, { idempotencyKey: `${order}-r` });
  assert.equal(p.status, 'partially_refunded');
  const events = await hub.payments.events(p.id);
  assert.equal(events.length, 2);
  const page = await hub.payments.list({ order_id: order });
  assert.equal(page.payments.length, 1);
  const link = await hub.paymentLinks.create({ description: 'Kaos', amount: 75000, channels: [{ method: 'qris', channel: 'qris' }], provider: 'test' });
  assert.equal(link.status, 'active');
  assert.equal((await hub.paymentLinks.deactivate(link.id)).status, 'deactivated');
  await assert.rejects(hub.payments.simulate(p.id, 'paid'), (e) => e.code === 'invalid_state');
});
