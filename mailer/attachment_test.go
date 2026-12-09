package mailer

import (
	"strings"
	"testing"
)

func TestPrepareMessageWithAttachment(t *testing.T) {
	prepared, err := prepareMessage(Message{
		To:      []string{"alice@example.com"},
		Subject: "Report",
		Text:    "attached report",
		Attachments: []Attachment{{
			Filename: "report.txt", ContentType: "text/plain", Data: []byte("hello"),
		}},
	}, "noreply@example.com")
	if err != nil {
		t.Fatal(err)
	}
	data := string(prepared.data)
	for _, expected := range []string{
		"multipart/mixed",
		"Content-Type: text/plain",
		"Content-Transfer-Encoding: base64",
		"Content-Disposition: attachment",
		"report.txt",
		"aGVsbG8=",
	} {
		if !strings.Contains(data, expected) {
			t.Fatalf("attachment data missing %q:\n%s", expected, data)
		}
	}
}

func TestPrepareMessageRejectsUnsafeAttachment(t *testing.T) {
	for _, attachment := range []Attachment{
		{Filename: "../secret.txt", Data: []byte("x")},
		{Filename: "bad\r\nX-Injected: yes", Data: []byte("x")},
		{Filename: "valid.txt", ContentType: "text/plain\r\nX-Evil: yes", Data: []byte("x")},
	} {
		if _, err := prepareMessage(Message{
			To: []string{"alice@example.com"}, Subject: "x", Text: "body",
			Attachments: []Attachment{attachment},
		}, "noreply@example.com"); err == nil {
			t.Fatalf("unsafe attachment should fail: %#v", attachment)
		}
	}
}
