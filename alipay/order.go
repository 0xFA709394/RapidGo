package alipay

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// PagePayRequest 是电脑网站支付（alipay.trade.page.pay）参数。
type PagePayRequest struct {
	OutTradeNo     string
	TotalAmount    string
	Subject        string
	Body           string
	ProductCode    string
	ReturnURL      string
	NotifyURL      string
	TimeoutExpress string
}

// AppPayRequest 是 APP 支付（alipay.trade.app.pay）参数。
type AppPayRequest struct {
	OutTradeNo     string
	TotalAmount    string
	Subject        string
	Body           string
	NotifyURL      string
	TimeoutExpress string
}

// PrecreateRequest 是当面付/扫码支付（alipay.trade.precreate）参数。
type PrecreateRequest struct {
	OutTradeNo  string
	TotalAmount string
	Subject     string
	Body        string
	NotifyURL   string
}

// RefundRequest 是退款（alipay.trade.refund）参数。
type RefundRequest struct {
	OutTradeNo   string
	OutRequestNo string
	RefundAmount string
	RefundReason string
}

// PrecreateResult 是当面付预下单结果。
type PrecreateResult struct {
	Code       string `json:"code"`
	Msg        string `json:"msg"`
	OutTradeNo string `json:"out_trade_no"`
	QRCode     string `json:"qr_code"`
}

// TradeQueryResult 是交易查询结果（常用字段）。
type TradeQueryResult struct {
	Code        string `json:"code"`
	Msg         string `json:"msg"`
	OutTradeNo  string `json:"out_trade_no"`
	TradeNo     string `json:"trade_no"`
	TradeStatus string `json:"trade_status"`
	TotalAmount string `json:"total_amount"`
	BuyerUserID string `json:"buyer_user_id"`
	SendPayDate string `json:"send_pay_date"`
}

// RefundResult 是退款结果。
type RefundResult struct {
	Code       string `json:"code"`
	Msg        string `json:"msg"`
	OutTradeNo string `json:"out_trade_no"`
	TradeNo    string `json:"trade_no"`
	FundChange string `json:"fund_change"`
	RefundFee  string `json:"refund_fee"`
}

// PagePayURL 生成电脑网站支付跳转 URL。
func (c *Client) PagePayURL(ctx context.Context, req PagePayRequest) (string, error) {
	if err := validateOrder(req.OutTradeNo, req.TotalAmount, req.Subject); err != nil {
		return "", err
	}
	product := req.ProductCode
	if product == "" {
		product = "FAST_INSTANT_TRADE_PAY"
	}
	biz := map[string]any{
		"out_trade_no": req.OutTradeNo,
		"total_amount": req.TotalAmount,
		"subject":      req.Subject,
		"product_code": product,
	}
	if req.Body != "" {
		biz["body"] = req.Body
	}
	if req.TimeoutExpress != "" {
		biz["timeout_express"] = req.TimeoutExpress
	}
	params := c.commonParams("alipay.trade.page.pay", c.notifyURLOrDefault(req.NotifyURL))
	if req.ReturnURL != "" {
		params["return_url"] = req.ReturnURL
	}
	data, _ := json.Marshal(biz)
	params["biz_content"] = string(data)
	values, err := c.buildSignedParams(params)
	if err != nil {
		return "", err
	}
	return c.endpoint + "?" + values.Encode(), nil
}

// AppPayOrderString 生成 APP 支付 orderString。
func (c *Client) AppPayOrderString(ctx context.Context, req AppPayRequest) (string, error) {
	if err := validateOrder(req.OutTradeNo, req.TotalAmount, req.Subject); err != nil {
		return "", err
	}
	biz := map[string]any{
		"out_trade_no": req.OutTradeNo,
		"total_amount": req.TotalAmount,
		"subject":      req.Subject,
		"product_code": "QUICK_MSECURITY_PAY",
	}
	if req.Body != "" {
		biz["body"] = req.Body
	}
	if req.TimeoutExpress != "" {
		biz["timeout_express"] = req.TimeoutExpress
	}
	params := c.commonParams("alipay.trade.app.pay", c.notifyURLOrDefault(req.NotifyURL))
	data, _ := json.Marshal(biz)
	params["biz_content"] = string(data)
	values, err := c.buildSignedParams(params)
	if err != nil {
		return "", err
	}
	return values.Encode(), nil
}

// Precreate 创建当面付/扫码预订单。
func (c *Client) Precreate(ctx context.Context, req PrecreateRequest) (*PrecreateResult, error) {
	if err := validateOrder(req.OutTradeNo, req.TotalAmount, req.Subject); err != nil {
		return nil, err
	}
	biz := map[string]any{
		"out_trade_no": req.OutTradeNo,
		"total_amount": req.TotalAmount,
		"subject":      req.Subject,
		"product_code": "FACE_TO_FACE_PAYMENT",
	}
	if req.Body != "" {
		biz["body"] = req.Body
	}
	var out PrecreateResult
	extra := map[string]string{"notify_url": c.notifyURLOrDefault(req.NotifyURL)}
	if err := c.do(ctx, "alipay.trade.precreate", biz, extra, &out); err != nil {
		return nil, err
	}
	if out.QRCode == "" {
		return nil, fmt.Errorf("alipay: missing qr_code")
	}
	return &out, nil
}

// Query 按商户订单号查询交易。
func (c *Client) Query(ctx context.Context, outTradeNo string) (*TradeQueryResult, error) {
	outTradeNo = strings.TrimSpace(outTradeNo)
	if outTradeNo == "" {
		return nil, fmt.Errorf("alipay: out trade no required")
	}
	biz := map[string]any{"out_trade_no": outTradeNo}
	var out TradeQueryResult
	if err := c.do(ctx, "alipay.trade.query", biz, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Close 关闭未支付交易。
func (c *Client) Close(ctx context.Context, outTradeNo string) error {
	outTradeNo = strings.TrimSpace(outTradeNo)
	if outTradeNo == "" {
		return fmt.Errorf("alipay: out trade no required")
	}
	biz := map[string]any{"out_trade_no": outTradeNo}
	return c.do(ctx, "alipay.trade.close", biz, nil, nil)
}

// Refund 发起退款。
func (c *Client) Refund(ctx context.Context, req RefundRequest) (*RefundResult, error) {
	if strings.TrimSpace(req.OutTradeNo) == "" {
		return nil, fmt.Errorf("alipay: out trade no required")
	}
	if strings.TrimSpace(req.OutRequestNo) == "" {
		return nil, fmt.Errorf("alipay: out request no required")
	}
	if err := validateAmount(req.RefundAmount); err != nil {
		return nil, err
	}
	biz := map[string]any{
		"out_trade_no":   req.OutTradeNo,
		"out_request_no": req.OutRequestNo,
		"refund_amount":  req.RefundAmount,
	}
	if req.RefundReason != "" {
		biz["refund_reason"] = req.RefundReason
	}
	var out RefundResult
	if err := c.do(ctx, "alipay.trade.refund", biz, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func validateOrder(outTradeNo, amount, subject string) error {
	if strings.TrimSpace(outTradeNo) == "" {
		return fmt.Errorf("alipay: out trade no required")
	}
	if strings.TrimSpace(subject) == "" {
		return fmt.Errorf("alipay: subject required")
	}
	return validateAmount(amount)
}

func validateAmount(amount string) error {
	amount = strings.TrimSpace(amount)
	if amount == "" {
		return fmt.Errorf("alipay: total amount required")
	}
	// 只接受非负十进制金额，最多两位小数，避免科学计数法/负值/超精度。
	parts := strings.Split(amount, ".")
	if len(parts) > 2 || parts[0] == "" {
		return fmt.Errorf("alipay: invalid amount %q", amount)
	}
	for _, r := range parts[0] {
		if r < '0' || r > '9' {
			return fmt.Errorf("alipay: invalid amount %q", amount)
		}
	}
	if len(parts) == 2 {
		if len(parts[1]) == 0 || len(parts[1]) > 2 {
			return fmt.Errorf("alipay: invalid amount %q", amount)
		}
		for _, r := range parts[1] {
			if r < '0' || r > '9' {
				return fmt.Errorf("alipay: invalid amount %q", amount)
			}
		}
	}
	if value, err := strconv.ParseFloat(amount, 64); err != nil || value <= 0 {
		return fmt.Errorf("alipay: invalid amount %q", amount)
	}
	return nil
}
