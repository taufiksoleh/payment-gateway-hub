import hashlib
import hmac
import json
import time
from typing import Any, Dict, Optional, Union

SIGNATURE_HEADER = "X-Hub-Signature"


class InvalidSignatureError(Exception):
    """The webhook failed verification."""


def verify_webhook(raw_body: Union[bytes, str], header: Optional[str], secret: str,
                   tolerance_seconds: int = 300, now: Optional[int] = None) -> Dict[str, Any]:
    """Checks X-Hub-Signature against the raw request body and returns the event.

    Pass the body exactly as received, not re-serialized JSON.
    """
    body = raw_body.encode() if isinstance(raw_body, str) else raw_body
    now = int(time.time()) if now is None else now
    ts = None
    sigs = []
    for part in (header or "").split(","):
        key, sep, value = part.strip().partition("=")
        if not sep:
            continue
        if key == "t":
            ts = value
        elif key == "v1":
            sigs.append(value)
    if not ts or not ts.isdigit() or not sigs:
        raise InvalidSignatureError("missing timestamp or signature")
    if abs(now - int(ts)) > tolerance_seconds:
        raise InvalidSignatureError("timestamp outside the tolerance")
    want = hmac.new(secret.encode(), ts.encode() + b"." + body, hashlib.sha256).hexdigest()
    if not any(hmac.compare_digest(want.encode(), s.lower().encode()) for s in sigs):
        raise InvalidSignatureError("signature does not match")
    return json.loads(body)
