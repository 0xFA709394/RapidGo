package wechatpay

import (
	"context"
	"testing"
	"time"
)

func TestRefund(t *testing.T) {
	merchantKey := newRSAKey(t)
	platformKey := newRSAKey(t)
	now := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	_, srv := newFakeWeChat(t, &merchantKey.PublicKey, platformKey, func() time.Time { return now })
	client := newTestClient(t, srv, merchantKey, platformKey, func() time.Time { return now })

	refund, err := client.CreateRefund(context.Background(), RefundRequest{
		OutTradeNo:   "order-1",
		OutRefundNo:  "refund-1",
		Reason:       "商品质量问题",
		NotifyURL:    "https://example.com/refund",
		FundsAccount: "AVAILABLE",
		Amount:       RefundAmount{Total: 100, Refund: 40},
	})
	if err != nil {
		t.Fatal(err)
	}
	if refund.RefundID != "rf-1" || refund.Status != "PROCESSING" || refund.Amount.Refund != 40 {
		t.Fatalf("refund = %+v", refund)
	}

	query, err := client.QueryRefund(context.Background(), "refund-1")
	if err != nil {
		t.Fatal(err)
	}
	if query.Status != "SUCCESS" || query.Amount.PayerRefund != 40 {
		t.Fatalf("query = %+v", query)
	}
}

func TestRefundValidation(t *testing.T) {
	merchantKey := newRSAKey(t)
	platformKey := newRSAKey(t)
	now := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	_, srv := newFakeWeChat(t, &merchantKey.PublicKey, platformKey, func() time.Time { return now })
	client := newTestClient(t, srv, merchantKey, platformKey, func() time.Time { return now })

	cases := []RefundRequest{
		{OutRefundNo: "r", Amount: RefundAmount{Total: 100, Refund: 10}},
		{OutTradeNo: "o", Amount: RefundAmount{Total: 100, Refund: 10}},
		{OutTradeNo: "o/x", OutRefundNo: "r", Amount: RefundAmount{Total: 100, Refund: 10}},
		{OutTradeNo: "o", OutRefundNo: "r/x", Amount: RefundAmount{Total: 100, Refund: 10}},
		{OutTradeNo: "o", OutRefundNo: "r", Amount: RefundAmount{Total: 0, Refund: 10}},
		{OutTradeNo: "o", OutRefundNo: "r", Amount: RefundAmount{Total: 100, Refund: 0}},
		{OutTradeNo: "o", OutRefundNo: "r", Amount: RefundAmount{Total: 100, Refund: 101}},
		{OutTradeNo: "o", OutRefundNo: "r", FundsAccount: "BAD", Amount: RefundAmount{Total: 100, Refund: 10}},
	}
	for _, request := range cases {
		if _, err := client.CreateRefund(context.Background(), request); err == nil {
			t.Fatalf("request %+v should fail", request)
		}
	}
	if _, err := client.QueryRefund(context.Background(), ""); err == nil {
		t.Fatal("empty refund no should fail")
	}
}
