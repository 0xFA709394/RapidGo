package mailer_test

import (
	"context"
	"fmt"
	"net"
	"testing"

	"github.com/rapidgo/rapidgo/mailer"
)

func TestSMTPHealthCheck(t *testing.T) {
	server := newFakeSMTPServer(t)
	host, portText, _ := net.SplitHostPort(server.listener.Addr().String())
	port := 0
	_, _ = fmt.Sscanf(portText, "%d", &port)
	sender, err := mailer.NewSMTP(mailer.SMTPConfig{
		Host: host, Port: port, From: "noreply@example.com", TLSMode: mailer.TLSNone,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := sender.HealthCheck(context.Background()); err != nil {
		t.Fatal(err)
	}
	conversation := <-server.conversation
	if conversation.from != "" || len(conversation.recipients) != 0 || conversation.data != "" {
		t.Fatalf("health check sent mail: %#v", conversation)
	}
}

func TestSMTPHealthCheckFailure(t *testing.T) {
	sender, err := mailer.NewSMTP(mailer.SMTPConfig{
		Host: "127.0.0.1", Port: 1, TLSMode: mailer.TLSNone,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := sender.HealthCheck(context.Background()); err == nil {
		t.Fatal("expected unavailable SMTP error")
	}
}
