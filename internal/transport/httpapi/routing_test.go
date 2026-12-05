package httpapi_test

import (
	"testing"

	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway"
)

func TestRouting_SaveGetAndRouteAPayment(t *testing.T) {
	srv := newServer(t)
	apiKey, _ := merchantWithPaidPayment(t, srv, "Toko")

	type routing struct {
		Rules []struct {
			Method    string   `json:"method"`
			Providers []string `json:"providers"`
		} `json:"rules"`
		Default   []string `json:"default"`
		UpdatedAt *string  `json:"updated_at"`
	}
	var got routing
	if code := call(t, srv, "GET", "/v1/routing", apiKey, nil, nil, &got); code != 200 || len(got.Rules) != 0 || got.Default == nil || got.UpdatedAt != nil {
		t.Fatalf("empty routing: %d %+v", code, got)
	}

	body := map[string]any{
		"rules":   []map[string]any{{"method": "virtual_account", "providers": []string{"fake"}}},
		"default": []string{"fake"},
	}
	if code := call(t, srv, "PUT", "/v1/routing", apiKey, nil, body, &got); code != 200 || len(got.Rules) != 1 || got.UpdatedAt == nil {
		t.Fatalf("save: %d %+v", code, got)
	}
	if code := call(t, srv, "GET", "/v1/routing", apiKey, nil, nil, &got); code != 200 || got.Rules[0].Providers[0] != "fake" {
		t.Fatalf("read back: %d %+v", code, got)
	}

	// A payment without provider is routed.
	var p struct {
		Provider string `json:"provider"`
	}
	in := paymentBody("INV-ROUTED")
	delete(in, "provider")
	if code := call(t, srv, "POST", "/v1/payments", apiKey, nil, in, &p); code != 201 || p.Provider != "fake" {
		t.Fatalf("routed create: %d %+v", code, p)
	}
}

func TestRouting_Validation(t *testing.T) {
	srv := newServer(t)
	apiKey, _ := merchantWithPaidPayment(t, srv, "Toko")
	for name, body := range map[string]any{
		"unknown provider": map[string]any{"default": []string{"paypal"}},
		"empty providers":  map[string]any{"rules": []map[string]any{{"method": "qris", "providers": []string{}}}},
		"unknown field":    map[string]any{"defaults": []string{"fake"}},
	} {
		if r := do(t, srv, "PUT", "/v1/routing", apiKey, "", body); r.status != 422 || r.errorCode(t) != "invalid_input" {
			t.Errorf("%s: %d %s", name, r.status, r.body)
		}
	}

	// Without a provider or routing, creating a payment says what to do.
	in := paymentBody("INV-NOROUTE")
	delete(in, "provider")
	if r := do(t, srv, "POST", "/v1/payments", apiKey, "", in); r.status != 422 {
		t.Fatalf("no route: %d %s", r.status, r.body)
	}
}

func TestProviderHealth_ListsFailingChannels(t *testing.T) {
	srv, fake := newServerWithFake(t)
	apiKey, _ := merchantWithPaidPayment(t, srv, "Toko")

	var health struct {
		Channels []struct {
			Provider            string `json:"provider"`
			Channel             string `json:"channel"`
			State               string `json:"state"`
			ConsecutiveFailures int    `json:"consecutive_failures"`
		} `json:"channels"`
	}
	if code := call(t, srv, "GET", "/v1/providers/health", apiKey, nil, nil, &health); code != 200 || health.Channels == nil || len(health.Channels) != 0 {
		t.Fatalf("healthy: %d %+v", code, health)
	}

	fake.CreateErr = &gateway.ProviderError{Provider: "fake", StatusCode: 503, Message: "down"}
	if r := do(t, srv, "POST", "/v1/payments", apiKey, "", paymentBody("INV-DOWN")); r.status != 502 {
		t.Fatalf("create during outage: %d %s", r.status, r.body)
	}
	call(t, srv, "GET", "/v1/providers/health", apiKey, nil, nil, &health)
	if len(health.Channels) != 1 || health.Channels[0].Provider != "fake" || health.Channels[0].Channel != "bca" ||
		health.Channels[0].State != "closed" || health.Channels[0].ConsecutiveFailures != 1 {
		t.Fatalf("after one outage: %+v", health)
	}
}
