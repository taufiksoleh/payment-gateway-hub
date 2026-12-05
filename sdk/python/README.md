# Payment Gateway Hub: Python SDK

Python 3.9+, standard library only.

```python
from payment_gateway_hub import Hub, HubError, verify_webhook

hub = Hub("https://pay.example.com", api_key)
payment = hub.payments.create(
    {"order_id": "INV-1", "method": "virtual_account", "channel": "bca", "amount": 75000},
    idempotency_key="INV-1",
)
hub.payments.refund(payment["id"], amount=25000, reason="damaged", idempotency_key="INV-1-refund-1")

try:
    hub.payments.get("pay_missing")
except HubError as e:
    print(e.status, e.code, e.request_id)

# Webhooks: pass the raw body bytes.
event = verify_webhook(request.get_data(), request.headers.get("X-Hub-Signature"), webhook_secret)
```

Also: `payments.list/sync/simulate/events`, `payment_links`, `webhooks`, and
`request(method, path, body)`. Tests: `python -m unittest discover -s tests`.
