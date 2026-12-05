import json
import os
import pathlib
import threading
import time
import unittest
from http.server import BaseHTTPRequestHandler, HTTPServer

from payment_gateway_hub import Hub, HubError, InvalidSignatureError, verify_webhook

VECTORS = json.loads((pathlib.Path(__file__).parents[2] / "testdata" / "webhook-vectors.json").read_text())


class WebhookTest(unittest.TestCase):
    def test_vectors(self):
        for c in VECTORS["cases"]:
            with self.subTest(c["name"]):
                def verify():
                    return verify_webhook(VECTORS["body"], c["header"], VECTORS["secret"], VECTORS["tolerance_seconds"], c["now"])
                if c["valid"]:
                    event = verify()
                    self.assertEqual(event["id"], "evt_1")
                else:
                    self.assertRaises(InvalidSignatureError, verify)
        with self.assertRaises(InvalidSignatureError):
            verify_webhook(VECTORS["body"].encode(), VECTORS["header"], "wrong", now=VECTORS["timestamp"])


class _Handler(BaseHTTPRequestHandler):
    seen = []

    def log_message(self, *args):
        pass

    def _answer(self):
        length = int(self.headers.get("Content-Length") or 0)
        body = self.rfile.read(length).decode() if length else ""
        _Handler.seen.append((self.command, self.path, dict(self.headers), body))
        if self.command == "POST" and self.path == "/v1/payments":
            self.send_response(201)
            payload = b'{"id":"pay_1","status":"pending","action":{}}'
        elif self.path.startswith("/v1/payments?"):
            self.send_response(200)
            payload = b'{"payments":[]}'
        else:
            self.send_response(404)
            self.send_header("X-Request-Id", "req_1")
            payload = b'{"error":{"code":"not_found","message":"payment not found"}}'
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(payload)))
        self.end_headers()
        self.wfile.write(payload)

    do_GET = do_POST = _answer


class ClientTest(unittest.TestCase):
    def setUp(self):
        _Handler.seen = []
        self.server = HTTPServer(("127.0.0.1", 0), _Handler)
        threading.Thread(target=self.server.serve_forever, daemon=True).start()
        self.hub = Hub(f"http://127.0.0.1:{self.server.server_port}/", "key_1")

    def tearDown(self):
        self.server.shutdown()
        self.server.server_close()

    def test_requests_and_errors(self):
        p = self.hub.payments.create({"order_id": "INV-1", "method": "qris", "channel": "qris", "amount": 1000}, idempotency_key="INV-1")
        self.assertEqual(p["id"], "pay_1")
        method, path, headers, body = _Handler.seen[0]
        self.assertEqual(headers["Authorization"], "Bearer key_1")
        self.assertEqual(headers["Idempotency-Key"], "INV-1")
        self.assertEqual(json.loads(body)["amount"], 1000)

        self.hub.payments.list(status="paid", limit=5, cursor=None)
        self.assertEqual(_Handler.seen[1][1], "/v1/payments?status=paid&limit=5")

        with self.assertRaises(HubError) as ctx:
            self.hub.payments.get("pay/1")
        self.assertEqual((ctx.exception.status, ctx.exception.code, ctx.exception.request_id), (404, "not_found", "req_1"))
        self.assertEqual(_Handler.seen[2][1], "/v1/payments/pay%2F1")


@unittest.skipUnless(os.environ.get("HUB_URL") and os.environ.get("HUB_ADMIN_TOKEN"), "HUB_URL and HUB_ADMIN_TOKEN not set")
class AgainstHubTest(unittest.TestCase):
    """Runs the test-mode flow against a real hub (CI starts one)."""

    def test_flow(self):
        base = os.environ["HUB_URL"]
        merchant = Hub(base, os.environ["HUB_ADMIN_TOKEN"]).request("POST", "/v1/merchants", {"name": "Python SDK test"})
        hub = Hub(base, merchant["api_key"])
        hub.request("PUT", "/v1/gateways/test", {"environment": "sandbox"})

        order = f"PY-{time.time_ns()}"
        p = hub.payments.create({"order_id": order, "provider": "test", "method": "retail_outlet", "channel": "alfamart", "amount": 30000}, idempotency_key=order)
        self.assertEqual(p["status"], "pending")
        self.assertTrue(p["action"]["payment_code"])
        p = hub.payments.simulate(p["id"], "paid")
        self.assertEqual(p["status"], "paid")
        p = hub.payments.refund(p["id"], idempotency_key=order + "-r")
        self.assertEqual(p["status"], "refunded")
        self.assertEqual(len(hub.payments.events(p["id"])), 2)
        self.assertEqual(len(hub.payments.list(order_id=order)["payments"]), 1)
        self.assertGreaterEqual(len(hub.webhooks.list(payment_id=p["id"])["webhooks"]), 2)
        with self.assertRaises(HubError) as ctx:
            hub.payments.simulate(p["id"], "paid")
        self.assertEqual(ctx.exception.code, "invalid_state")


if __name__ == "__main__":
    unittest.main()
