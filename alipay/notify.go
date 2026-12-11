package alipay

import (
	"fmt"
	"net/url"
	"strings"
)

// Notify 是支付宝异步通知（常用字段）。
type Notify struct {
	AppID       string
	OutTradeNo  string
	TradeNo     string
	TradeStatus string
	TotalAmount string
	BuyerID     string
	SellerID    string
	NotifyTime  string
	Raw         url.Values
}

// VerifyNotify 校验支付宝异步通知签名并返回常用字段。
func (c *Client) VerifyNotify(form url.Values) (*Notify, error) {
	if len(form) == 0 {
		return nil, fmt.Errorf("%w: empty notification", ErrSignature)
	}
	signature := form.Get("sign")
	if signature == "" {
		return nil, fmt.Errorf("%w: notification sign missing", ErrSignature)
	}
	params := make(map[string]string, len(form))
	for key := range form {
		params[key] = form.Get(key)
	}
	if err := c.verifyParams(params, signature); err != nil {
		return nil, err
	}
	appID := form.Get("app_id")
	if appID != "" && appID != c.appID {
		return nil, fmt.Errorf("%w: notification app_id %q", ErrAppID, appID)
	}
	notify := &Notify{
		AppID:       appID,
		OutTradeNo:  strings.TrimSpace(form.Get("out_trade_no")),
		TradeNo:     strings.TrimSpace(form.Get("trade_no")),
		TradeStatus: strings.TrimSpace(form.Get("trade_status")),
		TotalAmount: strings.TrimSpace(form.Get("total_amount")),
		BuyerID:     strings.TrimSpace(form.Get("buyer_id")),
		SellerID:    strings.TrimSpace(form.Get("seller_id")),
		NotifyTime:  strings.TrimSpace(form.Get("notify_time")),
		Raw:         form,
	}
	if notify.OutTradeNo == "" {
		return nil, fmt.Errorf("%w: notification out_trade_no missing", ErrSignature)
	}
	return notify, nil
}
