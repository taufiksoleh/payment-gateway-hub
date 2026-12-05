//go:build sandbox

package faspay

import (
	"testing"

	"github.com/taufiksoleh/payment-gateway-hub/internal/domain"
	"github.com/taufiksoleh/payment-gateway-hub/internal/gateway/gatewaytest"
)

// Run with `make sandbox-test`. Faspay's integration team issues the
// development merchant id, user id and password.
func TestSandbox(t *testing.T) {
	cred := gatewaytest.SandboxSecrets(t, domain.ProviderFaspay, map[string]string{
		SecretMerchantID:   "FASPAY_SANDBOX_MERCHANT_ID",
		SecretMerchantName: "FASPAY_SANDBOX_MERCHANT_NAME",
		SecretUserID:       "FASPAY_SANDBOX_USER_ID",
		SecretPassword:     "FASPAY_SANDBOX_PASSWORD",
	})
	gatewaytest.RunSandboxCheck(t, New(Options{}), cred)
}
