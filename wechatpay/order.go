package wechatpay

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// Amount 是订单金额（单位：分）。
type Amount struct {
	Total    int64  `json:"total"`
	Currency string `json:"currency,omitempty"`
}

// JSAPIOrder 是 JSAPI/小程序下单参数。
type JSAPIOrder struct {
	Description string `json:"description"`
	OutTradeNo  string `json:"out_trade_no"`
	NotifyURL   string `json:"notify_url"`
	Amount      Amount `json:"amount"`
	Payer       struct {
		OpenID string `json:"openid"`
	} `json:"payer"`
	TimeExpire string `json:"time_expire,omitempty"`
	Attach     string `json:"attach,omitempty"`
}

// JSAPIResult 是 JSAPI 下单响应。
type JSAPIResult struct {
	PrepayID string `json:"prepay_id"`
}

// JSAPIParams 是可直接传给微信 JSAPI 的支付参数。
type JSAPIParams struct {
	AppID     string `json:"appId"`
	TimeStamp string `json:"timeStamp"`
	NonceStr  string `json:"nonceStr"`
	Package   string `json:"package"`
	SignType  string `json:"signType"`
	PaySign   string `json:"paySign"`
}

// NativeOrder 是 Native 扫码支付下单参数。
type NativeOrder struct {
	Description string `json:"description"`
	OutTradeNo  string `json:"out_trade_no"`
	NotifyURL   string `json:"notify_url"`
	Amount      Amount `json:"amount"`
	TimeExpire  string `json:"time_expire,omitempty"`
	Attach      string `json:"attach,omitempty"`
}

// NativeResult 是 Native 下单响应。
type NativeResult struct {
	CodeURL string `json:"code_url"`
}

// Transaction 是查询订单响应（仅列出常用字段）。
type Transaction struct {
	AppID          string `json:"appid"`
	MchID          string `json:"mchid"`
	OutTradeNo     string `json:"out_trade_no"`
	TransactionID  string `json:"transaction_id"`
	TradeType      string `json:"trade_type"`
	TradeState     string `json:"trade_state"`
	TradeStateDesc string `json:"trade_state_desc"`
	SuccessTime    string `json:"success_time"`
	Payer          struct {
		OpenID string `json:"openid"`
	} `json:"payer"`
	Amount struct {
		Total      int64  `json:"total"`
		Currency   string `json:"currency"`
		PayerTotal int64  `json:"payer_total"`
	} `json:"amount"`
}

// CreateJSAPI 创建 JSAPI/小程序预支付订单。
func (c *Client) CreateJSAPI(ctx context.Context, order JSAPIOrder) (*JSAPIResult, error) {
	if err := validateOrder(order.Description, order.OutTradeNo, order.NotifyURL, order.Amount.Total); err != nil {
		return nil, err
	}
	if strings.TrimSpace(order.Payer.OpenID) == "" {
		return nil, fmt.Errorf("wechatpay: payer openid required")
	}
	body := map[string]any{
		"appid":        c.appID,
		"mchid":        c.mchID,
		"description":  order.Description,
		"out_trade_no": order.OutTradeNo,
		"notify_url":   order.NotifyURL,
		"amount":       order.Amount,
		"payer":        map[string]string{"openid": order.Payer.OpenID},
	}
	if order.TimeExpire != "" {
		body["time_expire"] = order.TimeExpire
	}
	if order.Attach != "" {
		body["attach"] = order.Attach
	}
	var out JSAPIResult
	if err := c.do(ctx, "POST", "/v3/pay/transactions/jsapi", nil, body, &out); err != nil {
		return nil, err
	}
	if out.PrepayID == "" {
		return nil, fmt.Errorf("wechatpay: missing prepay_id")
	}
	return &out, nil
}

// CreateNative 创建 Native 扫码支付订单。
func (c *Client) CreateNative(ctx context.Context, order NativeOrder) (*NativeResult, error) {
	if err := validateOrder(order.Description, order.OutTradeNo, order.NotifyURL, order.Amount.Total); err != nil {
		return nil, err
	}
	body := map[string]any{
		"appid":        c.appID,
		"mchid":        c.mchID,
		"description":  order.Description,
		"out_trade_no": order.OutTradeNo,
		"notify_url":   order.NotifyURL,
		"amount":       order.Amount,
	}
	if order.TimeExpire != "" {
		body["time_expire"] = order.TimeExpire
	}
	if order.Attach != "" {
		body["attach"] = order.Attach
	}
	var out NativeResult
	if err := c.do(ctx, "POST", "/v3/pay/transactions/native", nil, body, &out); err != nil {
		return nil, err
	}
	if out.CodeURL == "" {
		return nil, fmt.Errorf("wechatpay: missing code_url")
	}
	return &out, nil
}

// JSAPIParams 生成前端调起支付所需参数。
func (c *Client) JSAPIParams(prepayID string) (*JSAPIParams, error) {
	prepayID = strings.TrimSpace(prepayID)
	if prepayID == "" {
		return nil, fmt.Errorf("wechatpay: prepay id required")
	}
	timestamp := strconv.FormatInt(c.now().Unix(), 10)
	nonce := c.nonce()
	pkg := "prepay_id=" + prepayID
	message := c.appID + "\n" + timestamp + "\n" + nonce + "\n" + pkg + "\n"
	signature, err := signRSA(c.privateKey, message)
	if err != nil {
		return nil, err
	}
	return &JSAPIParams{
		AppID:     c.appID,
		TimeStamp: timestamp,
		NonceStr:  nonce,
		Package:   pkg,
		SignType:  "RSA",
		PaySign:   signature,
	}, nil
}

// QueryOrder 按商户订单号查询订单。
func (c *Client) QueryOrder(ctx context.Context, outTradeNo string) (*Transaction, error) {
	outTradeNo = strings.TrimSpace(outTradeNo)
	if outTradeNo == "" {
		return nil, fmt.Errorf("wechatpay: out trade no required")
	}
	query := url.Values{"mchid": []string{c.mchID}}
	var out Transaction
	path := "/v3/pay/transactions/out-trade-no/" + url.PathEscape(outTradeNo)
	if err := c.do(ctx, "GET", path, query, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// CloseOrder 关闭未支付订单；已支付订单需走退款。
func (c *Client) CloseOrder(ctx context.Context, outTradeNo string) error {
	outTradeNo = strings.TrimSpace(outTradeNo)
	if outTradeNo == "" || strings.Contains(outTradeNo, "/") {
		return fmt.Errorf("wechatpay: invalid out trade no")
	}
	path := "/v3/pay/transactions/out-trade-no/" + outTradeNo + "/close"
	return c.do(ctx, "POST", path, nil, map[string]string{"mchid": c.mchID}, nil)
}

func validateOrder(description, outTradeNo, notifyURL string, total int64) error {
	if strings.TrimSpace(description) == "" {
		return fmt.Errorf("wechatpay: description required")
	}
	if strings.TrimSpace(outTradeNo) == "" {
		return fmt.Errorf("wechatpay: out_trade_no required")
	}
	if strings.TrimSpace(notifyURL) == "" {
		return fmt.Errorf("wechatpay: notify_url required")
	}
	if total <= 0 {
		return fmt.Errorf("wechatpay: amount total must be positive")
	}
	return nil
}
