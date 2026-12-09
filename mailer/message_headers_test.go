package mailer

import (
	"strings"
	"testing"
)

func TestPrepareMessageReplyToMessageIDAndHeaders(t *testing.T) {
	prepared, err := prepareMessage(Message{
		From:      "sender@example.com",
		To:        []string{"alice@example.com"},
		ReplyTo:   "Support <support@example.com>",
		MessageID: "message-42@example.com",
		Subject:   "Hello",
		Text:      "body",
		Headers: map[string]string{
			"List-Unsubscribe": "<https://example.com/unsubscribe>",
			"X-Priority":       "1",
		},
	}, "")
	if err != nil {
		t.Fatal(err)
	}
	data := string(prepared.data)
	for _, expected := range []string{
		"Reply-To: \"Support\" <support@example.com>\r\n",
		"Message-ID: <message-42@example.com>\r\n",
		"List-Unsubscribe: <https://example.com/unsubscribe>\r\n",
		"X-Priority: 1\r\n",
	} {
		if !strings.Contains(data, expected) {
			t.Fatalf("message missing %q:\n%s", expected, data)
		}
	}
	if len(prepared.recipients) != 1 || prepared.recipients[0] != "alice@example.com" {
		t.Fatalf("Reply-To must not become envelope recipient: %#v", prepared.recipients)
	}
}

func TestPrepareMessageRejectsInvalidHeaders(t *testing.T) {
	tests := []struct {
		name    string
		message Message
	}{
		{name: "reply-to injection", message: Message{ReplyTo: "support@example.com\r\nX-Bad: 1"}},
		{name: "message ID space", message: Message{MessageID: "bad id@example.com"}},
		{name: "message ID newline", message: Message{MessageID: "id@example.com\r\nX-Bad: 1"}},
		{name: "reserved header", message: Message{Headers: map[string]string{"Subject": "other"}}},
		{name: "duplicate header", message: Message{Headers: map[string]string{"X-Test": "1", "x-test": "2"}}},
		{name: "header value injection", message: Message{Headers: map[string]string{"X-Test": "one\r\nX-Bad: 2"}}},
		{name: "invalid header name", message: Message{Headers: map[string]string{"X-Test:": "1"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.message.From = "sender@example.com"
			tt.message.To = []string{"alice@example.com"}
			tt.message.Text = "body"
			if _, err := prepareMessage(tt.message, ""); err == nil {
				t.Fatal("expected header validation error")
			}
		})
	}
}
