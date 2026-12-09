package mailer

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/smtp"
	"strconv"
	"time"
)

// TLSMode 控制 SMTP 连接加密方式。
type TLSMode string

const (
	TLSStartTLS TLSMode = "starttls"
	TLSImplicit TLSMode = "implicit"
	TLSNone     TLSMode = "none"
)

// SMTPConfig 配置 SMTP 服务器。Username 为空时不执行 AUTH。
type SMTPConfig struct {
	Host      string
	Port      int
	Username  string
	Password  string
	From      string
	TLSMode   TLSMode
	TLSConfig *tls.Config
	Timeout   time.Duration
}

// SMTP 使用标准 net/smtp 发送邮件，每次 Send 建立独立连接。
type SMTP struct {
	config SMTPConfig
}

var _ Sender = (*SMTP)(nil)

// NewSMTP 创建 SMTP 发送器。Port 零值在 implicit 下为 465，其他模式为 587。
func NewSMTP(config SMTPConfig) (*SMTP, error) {
	if config.Host == "" {
		return nil, errors.New("mailer: smtp host required")
	}
	if config.Port < 0 || config.Port > 65535 || config.Timeout < 0 {
		return nil, errors.New("mailer: invalid smtp port or timeout")
	}
	if config.TLSMode == "" {
		config.TLSMode = TLSStartTLS
	}
	switch config.TLSMode {
	case TLSStartTLS, TLSImplicit, TLSNone:
	default:
		return nil, fmt.Errorf("mailer: unsupported TLS mode %q", config.TLSMode)
	}
	if config.Port == 0 {
		config.Port = 587
		if config.TLSMode == TLSImplicit {
			config.Port = 465
		}
	}
	if config.Timeout == 0 {
		config.Timeout = 10 * time.Second
	}
	if _, err := parseAddress(config.From); config.From != "" && err != nil {
		return nil, fmt.Errorf("mailer: invalid default from: %w", err)
	}
	return &SMTP{config: config}, nil
}

// Send 校验并发送邮件，Context 取消会中断连接、TLS 握手或 SMTP 读写。
func (s *SMTP) Send(ctx context.Context, message Message) error {
	prepared, err := prepareMessage(message, s.config.From)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	client, connection, err := s.open(ctx)
	if err != nil {
		return err
	}
	defer connection.Close()
	defer client.Close()
	if err := client.Mail(prepared.from); err != nil {
		return fmt.Errorf("mailer: MAIL FROM: %w", err)
	}
	for _, recipient := range prepared.recipients {
		if err := client.Rcpt(recipient); err != nil {
			return fmt.Errorf("mailer: RCPT TO %s: %w", recipient, err)
		}
	}
	writer, err := client.Data()
	if err != nil {
		return fmt.Errorf("mailer: DATA: %w", err)
	}
	if _, err := writer.Write(prepared.data); err != nil {
		_ = writer.Close()
		return fmt.Errorf("mailer: write message: %w", err)
	}
	if err := writer.Close(); err != nil {
		return fmt.Errorf("mailer: submit message: %w", err)
	}
	if err := client.Quit(); err != nil {
		return fmt.Errorf("mailer: quit smtp: %w", err)
	}
	return nil
}

// HealthCheck 建立 SMTP 连接、完成问候和 QUIT，不发送任何邮件。
func (s *SMTP) HealthCheck(ctx context.Context) error {
	client, connection, err := s.open(ctx)
	if err != nil {
		return err
	}
	defer connection.Close()
	defer client.Close()
	if err := client.Quit(); err != nil {
		return fmt.Errorf("mailer: health check quit: %w", err)
	}
	return nil
}

func (s *SMTP) open(ctx context.Context) (*smtp.Client, net.Conn, error) {
	address := net.JoinHostPort(s.config.Host, strconv.Itoa(s.config.Port))
	dialer := net.Dialer{Timeout: s.config.Timeout}
	connection, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, nil, fmt.Errorf("mailer: dial smtp: %w", err)
	}
	_ = connection.SetDeadline(time.Now().Add(s.config.Timeout))
	stopCancellation := context.AfterFunc(ctx, func() {
		_ = connection.SetDeadline(time.Now())
	})
	defer stopCancellation()
	closeOnError := func(err error) (*smtp.Client, net.Conn, error) {
		_ = connection.Close()
		return nil, nil, err
	}
	if s.config.TLSMode == TLSImplicit {
		tlsConnection := tls.Client(connection, s.tlsConfig())
		if err := tlsConnection.HandshakeContext(ctx); err != nil {
			return closeOnError(fmt.Errorf("mailer: TLS handshake: %w", err))
		}
		connection = tlsConnection
	}
	client, err := smtp.NewClient(connection, s.config.Host)
	if err != nil {
		return closeOnError(fmt.Errorf("mailer: smtp greeting: %w", err))
	}
	if s.config.TLSMode == TLSStartTLS {
		if ok, _ := client.Extension("STARTTLS"); !ok {
			_ = client.Close()
			return closeOnError(errors.New("mailer: smtp server does not support STARTTLS"))
		}
		if err := client.StartTLS(s.tlsConfig()); err != nil {
			_ = client.Close()
			return closeOnError(fmt.Errorf("mailer: STARTTLS: %w", err))
		}
	}
	if s.config.Username != "" {
		auth := smtp.PlainAuth("", s.config.Username, s.config.Password, s.config.Host)
		if err := client.Auth(auth); err != nil {
			_ = client.Close()
			return closeOnError(fmt.Errorf("mailer: smtp auth: %w", err))
		}
	}
	return client, connection, nil
}

func (s *SMTP) tlsConfig() *tls.Config {
	config := s.config.TLSConfig
	if config == nil {
		config = &tls.Config{}
	} else {
		config = config.Clone()
	}
	if config.ServerName == "" {
		config.ServerName = s.config.Host
	}
	return config
}
