package wechatpay

import (
	"context"
	"fmt"
	"net/url"
	"strings"
)

// RefundAmount 是退款金额（单位：分）。Refund 为本次退款，Total 为原订单总额。
type RefundAmount struct {
	Refund   int64  `json:"refund"`
	Total    int64  `json:"total"`
	Currency string `json:"currency,omitempty"`
}

// RefundRequest 是申请退款参数。
type RefundRequest struct {
	OutTradeNo   string       `json:"out_trade_no"`
	OutRefundNo  string       `json:"out_refund_no"`
	Reason       string       `json:"reason,omitempty"`
	NotifyURL    string       `json:"notify_url,omitempty"`
	FundsAccount string       `json:"funds_account,omitempty"` // AVAILABLE / UNSETTLED
	Amount       RefundAmount `json:"amount"`
}

// Refund 是退款申请/查询响应（仅列出常用字段）。
type Refund struct {
	RefundID            string `json:"refund_id"`
	OutRefundNo         string `json:"out_refund_no"`
	TransactionID       string `json:"transaction_id"`
	OutTradeNo          string `json:"out_trade_no"`
	Channel             string `json:"channel"`
	UserReceivedAccount string `json:"user_received_account"`
	SuccessTime         string `json:"success_time"`
	CreateTime          string `json:"create_time"`
	Status              string `json:"status"`
	FundsAccount        string `json:"funds_account"`
	Amount              struct {
		Total            int64  `json:"total"`
		Refund           int64  `json:"refund"`
		PayerTotal       int64  `json:"payer_total"`
		PayerRefund      int64  `json:"payer_refund"`
		SettlementTotal  int64  `json:"settlement_total"`
		SettlementRefund int64  `json:"settlement_refund"`
		Currency         string `json:"currency"`
		From             []struct {
			Account     string `json:"account"`
			Amount      int64  `json:"amount"`
			Description string `json:"description"`
		} `json:"from"`
	} `json:"amount"`
}

// CreateRefund 申请退款；同一 out_refund_no 重试是幂等的。
func (c *Client) CreateRefund(ctx context.Context, request RefundRequest) (*Refund, error) {
	if err := validateRefund(request); err != nil {
		return nil, err
	}
	amount := request.Amount
	if amount.Currency == "" {
		amount.Currency = "CNY"
	}
	body := map[string]any{
		"out_trade_no":  request.OutTradeNo,
		"out_refund_no": request.OutRefundNo,
		"amount":        amount,
	}
	if request.Reason != "" {
		body["reason"] = request.Reason
	}
	if request.NotifyURL != "" {
		body["notify_url"] = request.NotifyURL
	}
	if request.FundsAccount != "" {
		body["funds_account"] = request.FundsAccount
	}
	var out Refund
	if err := c.do(ctx, "POST", "/v3/refund/domestic/refunds", nil, body, &out); err != nil {
		return nil, err
	}
	if out.RefundID == "" && out.Status == "" {
		return nil, fmt.Errorf("wechatpay: missing refund result")
	}
	return &out, nil
}

// QueryRefund 按商户退款单号查询退款。
func (c *Client) QueryRefund(ctx context.Context, outRefundNo string) (*Refund, error) {
	outRefundNo = strings.TrimSpace(outRefundNo)
	if outRefundNo == "" || strings.Contains(outRefundNo, "/") {
		return nil, fmt.Errorf("wechatpay: invalid out refund no")
	}
	var out Refund
	path := "/v3/refund/domestic/refunds/" + url.PathEscape(outRefundNo)
	if err := c.do(ctx, "GET", path, nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func validateRefund(request RefundRequest) error {
	if strings.TrimSpace(request.OutTradeNo) == "" || strings.Contains(request.OutTradeNo, "/") {
		return fmt.Errorf("wechatpay: invalid out trade no")
	}
	if strings.TrimSpace(request.OutRefundNo) == "" || strings.Contains(request.OutRefundNo, "/") {
		return fmt.Errorf("wechatpay: invalid out refund no")
	}
	if request.Amount.Total <= 0 {
		return fmt.Errorf("wechatpay: refund total must be positive")
	}
	if request.Amount.Refund <= 0 || request.Amount.Refund > request.Amount.Total {
		return fmt.Errorf("wechatpay: refund amount must be 1-total")
	}
	if len(request.Reason) > 80 {
		return fmt.Errorf("wechatpay: refund reason too long")
	}
	switch request.FundsAccount {
	case "", "AVAILABLE", "UNSETTLED":
	default:
		return fmt.Errorf("wechatpay: invalid funds account")
	}
	return nil
}
