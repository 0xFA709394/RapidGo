package mailer_test

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/rapidgo/rapidgo/mailer"
)

type smtpConversation struct {
	from       string
	recipients []string
	data       string
}

type fakeSMTPServer struct {
	listener     net.Listener
	conversation chan smtpConversation
	errors       chan error
}

func newFakeSMTPServer(t *testing.T) *fakeSMTPServer {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &fakeSMTPServer{
		listener:     listener,
		conversation: make(chan smtpConversation, 1),
		errors:       make(chan error, 1),
	}
	go server.serve()
	t.Cleanup(func() { _ = listener.Close() })
	return server
}

func (s *fakeSMTPServer) serve() {
	connection, err := s.listener.Accept()
	if err != nil {
		s.errors <- err
		return
	}
	defer connection.Close()
	reader := bufio.NewReader(connection)
	conversation := smtpConversation{}
	write := func(response string) error {
		_, err := fmt.Fprint(connection, response)
		return err
	}
	if err := write("220 localhost ESMTP ready\r\n"); err != nil {
		s.errors <- err
		return
	}
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			s.errors <- err
			return
		}
		command := strings.ToUpper(line)
		switch {
		case strings.HasPrefix(command, "EHLO"), strings.HasPrefix(command, "HELO"):
			err = write("250-localhost\r\n250 8BITMIME\r\n")
		case strings.HasPrefix(command, "MAIL FROM:"):
			conversation.from = strings.TrimSpace(strings.TrimPrefix(line, "MAIL FROM:"))
			err = write("250 OK\r\n")
		case strings.HasPrefix(command, "RCPT TO:"):
			conversation.recipients = append(conversation.recipients, strings.TrimSpace(strings.TrimPrefix(line, "RCPT TO:")))
			err = write("250 OK\r\n")
		case strings.HasPrefix(command, "DATA"):
			if err = write("354 End data with <CR><LF>.<CR><LF>\r\n"); err == nil {
				var data strings.Builder
				for {
					line, readErr := reader.ReadString('\n')
					if readErr != nil {
						err = readErr
						break
					}
					if line == ".\r\n" {
						break
					}
					data.WriteString(line)
				}
				conversation.data = data.String()
				if err == nil {
					err = write("250 queued\r\n")
				}
			}
		case strings.HasPrefix(command, "QUIT"):
			_ = write("221 bye\r\n")
			s.conversation <- conversation
			return
		default:
			err = write("250 OK\r\n")
		}
		if err != nil {
			s.errors <- err
			return
		}
	}
}

func TestSMTPSendMultipartMessage(t *testing.T) {
	server := newFakeSMTPServer(t)
	host, portText, _ := net.SplitHostPort(server.listener.Addr().String())
	port := 0
	_, _ = fmt.Sscanf(portText, "%d", &port)
	sender, err := mailer.NewSMTP(mailer.SMTPConfig{
		Host: host, Port: port, From: "RapidGo <noreply@example.com>", TLSMode: mailer.TLSNone,
	})
	if err != nil {
		t.Fatal(err)
	}
	err = sender.Send(context.Background(), mailer.Message{
		To:      []string{"Alice <alice@example.com>"},
		Cc:      []string{"carol@example.com"},
		Bcc:     []string{"bob@example.com", "alice@example.com"},
		Subject: "欢迎使用 RapidGo",
		Text:    "你好，纯文本",
		HTML:    "<p>你好，HTML</p>",
	})
	if err != nil {
		t.Fatal(err)
	}
	var conversation smtpConversation
	select {
	case conversation = <-server.conversation:
	case err := <-server.errors:
		t.Fatal(err)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for SMTP conversation")
	}
	if !strings.HasPrefix(conversation.from, "<noreply@example.com>") || len(conversation.recipients) != 3 {
		t.Fatalf("envelope = %#v", conversation)
	}
	if !strings.Contains(conversation.data, "multipart/alternative") ||
		!strings.Contains(conversation.data, "Subject: =?UTF-8?") ||
		!strings.Contains(conversation.data, "=E4=BD=A0=E5=A5=BD") {
		t.Fatalf("message data = %s", conversation.data)
	}
	if strings.Contains(conversation.data, "Bcc:") || strings.Contains(conversation.data, "bob@example.com") {
		t.Fatalf("Bcc leaked into message: %s", conversation.data)
	}
}

func TestSMTPValidatesMessageBeforeDial(t *testing.T) {
	sender, err := mailer.NewSMTP(mailer.SMTPConfig{
		Host: "127.0.0.1", Port: 1, From: "noreply@example.com", TLSMode: mailer.TLSNone,
	})
	if err != nil {
		t.Fatal(err)
	}
	tests := []mailer.Message{
		{To: []string{"alice@example.com"}, Subject: "subject", Text: ""},
		{To: nil, Subject: "subject", Text: "body"},
		{To: []string{"invalid"}, Subject: "subject", Text: "body"},
		{To: []string{"alice@example.com"}, Subject: "hello\r\nBcc: victim@example.com", Text: "body"},
		{From: "bad\r\nFrom: attacker@example.com", To: []string{"alice@example.com"}, Subject: "subject", Text: "body"},
	}
	for i, message := range tests {
		if err := sender.Send(context.Background(), message); err == nil {
			t.Fatalf("case %d: expected validation error", i)
		}
	}
}

func TestSMTPSendHonorsCanceledContext(t *testing.T) {
	sender, err := mailer.NewSMTP(mailer.SMTPConfig{
		Host: "127.0.0.1", Port: 1, From: "noreply@example.com", TLSMode: mailer.TLSNone,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err = sender.Send(ctx, mailer.Message{To: []string{"alice@example.com"}, Subject: "subject", Text: "body"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Send() error = %v", err)
	}
}

func TestNewSMTPValidatesConfig(t *testing.T) {
	if _, err := mailer.NewSMTP(mailer.SMTPConfig{}); err == nil {
		t.Fatal("expected host error")
	}
	if _, err := mailer.NewSMTP(mailer.SMTPConfig{Host: "smtp.example.com", TLSMode: "invalid"}); err == nil {
		t.Fatal("expected TLS mode error")
	}
	if _, err := mailer.NewSMTP(mailer.SMTPConfig{Host: "smtp.example.com", Port: -1}); err == nil {
		t.Fatal("expected port error")
	}
	if _, err := mailer.NewSMTP(mailer.SMTPConfig{Host: "smtp.example.com", From: "invalid"}); err == nil {
		t.Fatal("expected from error")
	}
}
