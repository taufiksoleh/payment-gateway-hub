package memory_test

import (
	"testing"

	"github.com/taufiksoleh/payment-gateway-hub/internal/notify"
	"github.com/taufiksoleh/payment-gateway-hub/internal/storage/memory"
	"github.com/taufiksoleh/payment-gateway-hub/internal/storage/storagetest"
)

func TestPaymentRepo_ListContract(t *testing.T) {
	storagetest.RunPaymentListContract(t, memory.NewPaymentRepo(nil), "mch_a", "mch_b", "pay_")
}

func TestPendingRefundsContract(t *testing.T) {
	storagetest.RunPendingRefundsContract(t, memory.NewPaymentRepo(nil), "mch_a", "pay_")
}

func TestOrderClaimsContract(t *testing.T) {
	storagetest.RunOrderClaimsContract(t, memory.NewOrderClaims(), "mch_a", "order-1")
}

func TestRoutingContract(t *testing.T) {
	storagetest.RunRoutingContract(t, memory.NewRoutingRepo(), "mch_a")
}

func TestSettlementContract(t *testing.T) {
	payments := memory.NewPaymentRepo(nil)
	storagetest.RunSettlementContract(t, payments, memory.NewSettlementRepo(payments), "mch_a", "s_")
}

func TestLinkContract(t *testing.T) {
	payments := memory.NewPaymentRepo(nil)
	storagetest.RunLinkContract(t, memory.NewLinkRepo(payments), payments, "mch_a", "l_")
}

func TestFeeContract(t *testing.T) {
	payments := memory.NewPaymentRepo(nil)
	storagetest.RunFeeContract(t, memory.NewFeeRepo(), payments, memory.NewSettlementRepo(payments), "mch_a", "f_")
}

func TestSavedMethodContract(t *testing.T) {
	storagetest.RunSavedMethodContract(t, memory.NewSavedMethodRepo(), memory.NewPaymentRepo(nil), "mch_a", "sm_")
}

func TestCustomerDataContract(t *testing.T) {
	ob := memory.NewOutbox(notify.EncodeEvent)
	storagetest.RunCustomerDataContract(t, memory.NewPaymentRepo(ob), ob, "mch_a", "cd_")
}

func TestAuditContract(t *testing.T) {
	storagetest.RunAuditContract(t, memory.NewAuditRepo(), "mch_a", "au_")
}

func TestConsoleContract(t *testing.T) {
	storagetest.RunConsoleContract(t, memory.NewConsoleRepo(), "mch_a", "c_")
}
