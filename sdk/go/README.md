# Payment Gateway Hub: Go SDK

Go 1.22+, standard library only.

```go
import hub "github.com/taufiksoleh/payment-gateway-hub/sdk/go"

c := hub.New("https://pay.example.com", os.Getenv("HUB_API_KEY"))
p, err := c.CreatePayment(ctx, hub.CreatePayment{
	OrderID: "INV-1", Method: "virtual_account", Channel: "bca", Amount: 75000,
}, hub.IdempotencyKey("INV-1"))
var herr *hub.Error
if errors.As(err, &herr) {
	log.Println(herr.StatusCode, herr.Code, herr.RequestID)
}

// Webhooks
body, _ := io.ReadAll(r.Body)
event, err := hub.VerifyWebhook(body, r.Header.Get(hub.SignatureHeader), secret)
```

Also: `GetPayment`, `ListPayments`, `Refund`, `SyncPayment`,
`SimulatePayment` (test mode), `PaymentEvents`, payment links and webhooks.
Tests: `go test ./...`.
