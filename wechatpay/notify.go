package wechatpay

import (
	"encoding/json"
	"fmt"
	"net/http"
)

// Notification 是支付结果通知。Resource 已解密到 Plaintext。
type Notification struct {
	ID           string `json:"id"`
	CreateTime   string `json:"create_time"`
	ResourceType string `json:"resource_type"`
	EventType    string `json:"event_type"`
	Summary      string `json:"summary"`
	Resource     struct {
		Algorithm      string `json:"algorithm"`
		Ciphertext     string `json:"ciphertext"`
		AssociatedData string `json:"associated_data"`
		Nonce          string `json:"nonce"`
		OriginalType   string `json:"original_type"`
	} `json:"resource"`
	Plaintext []byte `json:"-"`
}

// VerifyNotification 校验微信支付通知签名并解密 resource，返回明文。
func (c *Client) VerifyNotification(header http.Header, body []byte) (*Notification, error) {
	if c.platformKey == nil {
		return nil, fmt.Errorf("%w: platform cert required for notification verification", ErrInvalidConfig)
	}
	if err := c.verifyMessage(header, body); err != nil {
		return nil, err
	}
	var notification Notification
	if err := json.Unmarshal(body, &notification); err != nil {
		return nil, fmt.Errorf("wechatpay: decode notification: %w", err)
	}
	if notification.Resource.Ciphertext == "" {
		return nil, fmt.Errorf("wechatpay: notification resource missing")
	}
	plaintext, err := c.decryptResource(notification.Resource.Nonce, notification.Resource.AssociatedData, notification.Resource.Ciphertext)
	if err != nil {
		return nil, err
	}
	notification.Plaintext = plaintext
	return &notification, nil
}
