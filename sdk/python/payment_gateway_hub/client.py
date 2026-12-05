import json
import urllib.error
import urllib.parse
import urllib.request
from typing import Any, Dict, List, Optional


class HubError(Exception):
    """An error answer from the hub."""

    def __init__(self, status: int, code: str, message: str, field: Optional[str] = None, request_id: Optional[str] = None):
        detail = f" ({field})" if field else ""
        super().__init__(f"hub: {status} {code}: {message}{detail}")
        self.status = status
        self.code = code
        self.message = message
        self.field = field
        self.request_id = request_id


def _enc(value: str) -> str:
    return urllib.parse.quote(value, safe="")


def _query(params: Optional[Dict[str, Any]]) -> str:
    if not params:
        return ""
    clean = {k: str(v) for k, v in params.items() if v is not None and v != ""}
    return "?" + urllib.parse.urlencode(clean) if clean else ""


class Hub:
    """Client for the hub's API, authenticated with a merchant API key."""

    def __init__(self, base_url: str, api_key: str, timeout: float = 30.0):
        self.base_url = base_url.rstrip("/")
        self.api_key = api_key
        self.timeout = timeout
        self.payments = _Payments(self)
        self.payment_links = _PaymentLinks(self)
        self.webhooks = _Webhooks(self)

    def request(self, method: str, path: str, body: Any = None, idempotency_key: Optional[str] = None) -> Any:
        """Sends a request. idempotency_key makes creates and refunds safe to retry."""
        headers = {
            "Authorization": f"Bearer {self.api_key}",
            "Accept": "application/json",
            "User-Agent": "payment-gateway-hub-python",
        }
        data = None
        if body is not None:
            data = json.dumps(body).encode()
            headers["Content-Type"] = "application/json"
        if idempotency_key:
            headers["Idempotency-Key"] = idempotency_key
        req = urllib.request.Request(self.base_url + path, data=data, headers=headers, method=method)
        try:
            with urllib.request.urlopen(req, timeout=self.timeout) as resp:  # noqa: S310 - the hub URL is configured by the caller
                raw = resp.read()
        except urllib.error.HTTPError as e:
            raw = e.read()
            try:
                err = json.loads(raw).get("error", {})
            except ValueError:
                err = {}
            raise HubError(e.code, err.get("code", "http_error"), err.get("message", e.reason), err.get("field"), e.headers.get("X-Request-Id")) from None
        return json.loads(raw) if raw else None


class _Payments:
    def __init__(self, hub: Hub):
        self._hub = hub

    def create(self, params: Dict[str, Any], idempotency_key: Optional[str] = None) -> Dict[str, Any]:
        return self._hub.request("POST", "/v1/payments", params, idempotency_key)

    def get(self, payment_id: str) -> Dict[str, Any]:
        return self._hub.request("GET", f"/v1/payments/{_enc(payment_id)}")

    def list(self, **filters: Any) -> Dict[str, Any]:
        """Filters: status, provider, method, order_id, created_from, created_to, limit, cursor."""
        return self._hub.request("GET", "/v1/payments" + _query(filters))

    def refund(self, payment_id: str, amount: Optional[int] = None, reason: Optional[str] = None,
               idempotency_key: Optional[str] = None) -> Dict[str, Any]:
        body: Dict[str, Any] = {}
        if amount:
            body["amount"] = amount
        if reason:
            body["reason"] = reason
        return self._hub.request("POST", f"/v1/payments/{_enc(payment_id)}/refunds", body, idempotency_key)

    def sync(self, payment_id: str) -> Dict[str, Any]:
        return self._hub.request("POST", f"/v1/payments/{_enc(payment_id)}/sync")

    def simulate(self, payment_id: str, status: str, failure_reason: Optional[str] = None) -> Dict[str, Any]:
        """Test mode: settle a payment made with the "test" provider."""
        body = {"status": status}
        if failure_reason:
            body["failure_reason"] = failure_reason
        return self._hub.request("POST", f"/v1/payments/{_enc(payment_id)}/simulate", body)

    def events(self, payment_id: str) -> List[Dict[str, Any]]:
        return self._hub.request("GET", f"/v1/payments/{_enc(payment_id)}/events")["events"]


class _PaymentLinks:
    def __init__(self, hub: Hub):
        self._hub = hub

    def create(self, params: Dict[str, Any]) -> Dict[str, Any]:
        return self._hub.request("POST", "/v1/payment-links", params)

    def get(self, link_id: str) -> Dict[str, Any]:
        return self._hub.request("GET", f"/v1/payment-links/{_enc(link_id)}")

    def list(self, **filters: Any) -> Dict[str, Any]:
        return self._hub.request("GET", "/v1/payment-links" + _query(filters))

    def deactivate(self, link_id: str) -> Dict[str, Any]:
        return self._hub.request("POST", f"/v1/payment-links/{_enc(link_id)}/deactivate")


class _Webhooks:
    def __init__(self, hub: Hub):
        self._hub = hub

    def list(self, **filters: Any) -> Dict[str, Any]:
        """Filters: status (pending, delivered, dead), payment_id, limit, cursor."""
        return self._hub.request("GET", "/v1/webhooks" + _query(filters))

    def get(self, webhook_id: str) -> Dict[str, Any]:
        return self._hub.request("GET", f"/v1/webhooks/{_enc(webhook_id)}")

    def replay(self, webhook_id: str) -> Dict[str, Any]:
        return self._hub.request("POST", f"/v1/webhooks/{_enc(webhook_id)}/replay")
