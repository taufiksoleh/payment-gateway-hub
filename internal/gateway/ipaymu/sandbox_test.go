//go:build sandbox

package ipaymu

import (
	"testing"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway/gatewaytest"
)

// Run with `make sandbox-test`. Use the VA and API key from
// sandbox.ipaymu.com → Integration.
func TestSandbox(t *testing.T) {
	cred := gatewaytest.SandboxSecrets(t, domain.ProviderIPaymu, map[string]string{
		SecretVA:     "IPAYMU_SANDBOX_VA",
		SecretAPIKey: "IPAYMU_SANDBOX_API_KEY",
	})
	gatewaytest.RunSandboxCheck(t, New(Options{}), cred)
}
