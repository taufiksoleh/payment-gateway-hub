//go:build sandbox

package duitku_test

import (
	"testing"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway/duitku"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway/gatewaytest"
)

// Run with `make sandbox-test`. Use a sandbox project's merchant code and
// API key from sandbox.duitku.com.
func TestSandbox(t *testing.T) {
	cred := gatewaytest.SandboxSecrets(t, domain.ProviderDuitku, map[string]string{
		duitku.SecretMerchantCode: "DUITKU_SANDBOX_MERCHANT_CODE",
		duitku.SecretAPIKey:       "DUITKU_SANDBOX_API_KEY",
	})
	gatewaytest.RunSandboxCheck(t, duitku.New(duitku.Options{}), cred)
}
