"""Python client for Payment Gateway Hub. Standard library only.

    from payment_gateway_hub import Hub
    hub = Hub("https://pay.example.com", api_key)
    payment = hub.payments.create({...}, idempotency_key="INV-1")
"""

from .client import Hub, HubError
from .webhook import InvalidSignatureError, SIGNATURE_HEADER, verify_webhook

__all__ = ["Hub", "HubError", "InvalidSignatureError", "SIGNATURE_HEADER", "verify_webhook"]
