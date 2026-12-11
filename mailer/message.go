// Package mailer 提供文本/HTML 邮件消息和 SMTP 发送器。
package mailer

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/quotedprintable"
	"net/mail"
	"sort"
	"strings"
	"time"

	"github.com/rapidgo/rapidgo/uuid"
)

// Sender 是邮件发送接口，便于业务测试和接入第三方邮件服务。
type Sender interface {
	Send(ctx context.Context, message Message) error
}

// Attachment 是 Base64 编码的邮件附件，Filename 仅允许安全显示名。
type Attachment struct {
	Filename    string
	ContentType string
	Data        []byte
}

// Message 描述一封文本或 HTML 邮件。Bcc 只用于 SMTP 信封，不出现在邮件头中。
type Message struct {
	From        string
	To          []string
	Cc          []string
	Bcc         []string
	ReplyTo     string
	MessageID   string
	Subject     string
	Text        string
	HTML        string
	Headers     map[string]string
	Attachments []Attachment
}

type preparedMessage struct {
	from       string
	recipients []string
	data       []byte
}

func prepareMessage(message Message, defaultFrom string) (preparedMessage, error) {
	from := message.From
	if from == "" {
		from = defaultFrom
	}
	fromAddress, err := parseAddress(from)
	if err != nil {
		return preparedMessage{}, fmt.Errorf("mailer: invalid from address: %w", err)
	}
	to, toHeaders, err := parseAddresses(message.To)
	if err != nil {
		return preparedMessage{}, fmt.Errorf("mailer: invalid to address: %w", err)
	}
	cc, ccHeaders, err := parseAddresses(message.Cc)
	if err != nil {
		return preparedMessage{}, fmt.Errorf("mailer: invalid cc address: %w", err)
	}
	bcc, _, err := parseAddresses(message.Bcc)
	if err != nil {
		return preparedMessage{}, fmt.Errorf("mailer: invalid bcc address: %w", err)
	}
	if len(to)+len(cc)+len(bcc) == 0 {
		return preparedMessage{}, errors.New("mailer: at least one recipient required")
	}
	if strings.ContainsAny(message.Subject, "\r\n") {
		return preparedMessage{}, errors.New("mailer: subject contains newline")
	}
	if message.Text == "" && message.HTML == "" {
		return preparedMessage{}, errors.New("mailer: text or html body required")
	}
	var replyTo *mail.Address
	if message.ReplyTo != "" {
		replyTo, err = parseAddress(message.ReplyTo)
		if err != nil {
			return preparedMessage{}, fmt.Errorf("mailer: invalid reply-to address: %w", err)
		}
	}
	messageID, err := normalizeMessageID(message.MessageID)
	if err != nil {
		return preparedMessage{}, err
	}
	headers, err := normalizeHeaders(message.Headers)
	if err != nil {
		return preparedMessage{}, err
	}

	var data bytes.Buffer
	writeHeader := func(key, value string) {
		fmt.Fprintf(&data, "%s: %s\r\n", key, value)
	}
	writeHeader("From", fromAddress.String())
	if replyTo != nil {
		writeHeader("Reply-To", replyTo.String())
	}
	if len(toHeaders) > 0 {
		writeHeader("To", strings.Join(toHeaders, ", "))
	}
	if len(ccHeaders) > 0 {
		writeHeader("Cc", strings.Join(ccHeaders, ", "))
	}
	writeHeader("Subject", mime.QEncoding.Encode("UTF-8", message.Subject))
	writeHeader("Date", time.Now().Format(time.RFC1123Z))
	if messageID != "" {
		writeHeader("Message-ID", messageID)
	}
	writeHeader("MIME-Version", "1.0")
	for _, header := range headers {
		writeHeader(header.name, header.value)
	}
	mixedBoundary := ""
	if len(message.Attachments) > 0 {
		mixedBoundary = "rapidgo-mixed-" + uuid.NewString()
		writeHeader("Content-Type", `multipart/mixed; boundary="`+mixedBoundary+`"`)
		data.WriteString("\r\n")
		fmt.Fprintf(&data, "--%s\r\n", mixedBoundary)
	}
	if message.Text != "" && message.HTML != "" {
		boundary := "rapidgo-" + uuid.NewString()
		writeHeader("Content-Type", `multipart/alternative; boundary="`+boundary+`"`)
		data.WriteString("\r\n")
		writeBodyPart(&data, boundary, "text/plain", message.Text)
		writeBodyPart(&data, boundary, "text/html", message.HTML)
		fmt.Fprintf(&data, "--%s--\r\n", boundary)
	} else {
		contentType, body := "text/plain", message.Text
		if message.HTML != "" {
			contentType, body = "text/html", message.HTML
		}
		writeHeader("Content-Type", contentType+`; charset=UTF-8`)
		writeHeader("Content-Transfer-Encoding", "quoted-printable")
		data.WriteString("\r\n")
		writeQuotedPrintable(&data, body)
	}
	if mixedBoundary != "" {
		for _, attachment := range message.Attachments {
			if err := writeAttachment(&data, mixedBoundary, attachment); err != nil {
				return preparedMessage{}, err
			}
		}
		fmt.Fprintf(&data, "--%s--\r\n", mixedBoundary)
	}
	recipients := make([]string, 0, len(to)+len(cc)+len(bcc))
	seen := make(map[string]struct{}, cap(recipients))
	for _, group := range [][]string{to, cc, bcc} {
		for _, address := range group {
			if _, ok := seen[address]; ok {
				continue
			}
			seen[address] = struct{}{}
			recipients = append(recipients, address)
		}
	}
	return preparedMessage{from: fromAddress.Address, recipients: recipients, data: data.Bytes()}, nil
}

type messageHeader struct {
	name  string
	value string
}

func normalizeMessageID(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", nil
	}
	if strings.ContainsAny(value, "\r\n\x00") {
		return "", errors.New("mailer: invalid Message-ID")
	}
	hasOpen, hasClose := strings.HasPrefix(value, "<"), strings.HasSuffix(value, ">")
	if hasOpen != hasClose {
		return "", errors.New("mailer: invalid Message-ID")
	}
	if !hasOpen {
		value = "<" + value + ">"
	}
	if len(value) < 3 {
		return "", errors.New("mailer: invalid Message-ID")
	}
	inner := value[1 : len(value)-1]
	if strings.ContainsAny(inner, " \t\r\n<>") {
		return "", errors.New("mailer: invalid Message-ID")
	}
	return value, nil
}

func normalizeHeaders(input map[string]string) ([]messageHeader, error) {
	reserved := map[string]bool{
		"from": true, "to": true, "cc": true, "bcc": true, "reply-to": true,
		"message-id": true, "subject": true, "date": true, "mime-version": true,
		"content-type": true, "content-transfer-encoding": true,
	}
	headers := make([]messageHeader, 0, len(input))
	seen := map[string]bool{}
	for name, value := range input {
		if name == "" || strings.ContainsAny(value, "\r\n\x00") {
			return nil, errors.New("mailer: invalid custom header")
		}
		for _, char := range name {
			if char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || char == '-' {
				continue
			}
			return nil, errors.New("mailer: invalid custom header name")
		}
		normalized := strings.ToLower(name)
		if reserved[normalized] || seen[normalized] {
			return nil, errors.New("mailer: duplicate or reserved custom header")
		}
		seen[normalized] = true
		headers = append(headers, messageHeader{name: name, value: value})
	}
	sort.Slice(headers, func(i, j int) bool { return strings.ToLower(headers[i].name) < strings.ToLower(headers[j].name) })
	return headers, nil
}

func writeBodyPart(data *bytes.Buffer, boundary, contentType, body string) {
	fmt.Fprintf(data, "--%s\r\n", boundary)
	fmt.Fprintf(data, "Content-Type: %s; charset=UTF-8\r\n", contentType)
	data.WriteString("Content-Transfer-Encoding: quoted-printable\r\n\r\n")
	writeQuotedPrintable(data, body)
	data.WriteString("\r\n")
}

func writeAttachment(data *bytes.Buffer, boundary string, attachment Attachment) error {
	if attachment.Filename == "" || strings.ContainsAny(attachment.Filename, "\r\n\x00/\\") {
		return errors.New("mailer: invalid attachment filename")
	}
	contentType := attachment.ContentType
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	if strings.ContainsAny(contentType, "\r\n") {
		return errors.New("mailer: invalid attachment content type")
	}
	disposition := mime.FormatMediaType("attachment", map[string]string{"filename": attachment.Filename})
	if disposition == "" {
		return errors.New("mailer: invalid attachment filename")
	}
	data.WriteString("\r\n")
	fmt.Fprintf(data, "--%s\r\n", boundary)
	fmt.Fprintf(data, "Content-Type: %s\r\n", contentType)
	data.WriteString("Content-Transfer-Encoding: base64\r\n")
	fmt.Fprintf(data, "Content-Disposition: %s\r\n\r\n", disposition)
	encoder := base64.NewEncoder(base64.StdEncoding, data)
	if _, err := encoder.Write(attachment.Data); err != nil {
		return err
	}
	if err := encoder.Close(); err != nil {
		return err
	}
	data.WriteString("\r\n")
	return nil
}

func writeQuotedPrintable(data *bytes.Buffer, body string) {
	writer := quotedprintable.NewWriter(data)
	_, _ = io.WriteString(writer, body)
	_ = writer.Close()
}

func parseAddresses(input []string) ([]string, []string, error) {
	addresses := make([]string, 0, len(input))
	headers := make([]string, 0, len(input))
	for _, raw := range input {
		address, err := parseAddress(raw)
		if err != nil {
			return nil, nil, err
		}
		addresses = append(addresses, address.Address)
		headers = append(headers, address.String())
	}
	return addresses, headers, nil
}

func parseAddress(raw string) (*mail.Address, error) {
	if raw == "" || strings.ContainsAny(raw, "\r\n") {
		return nil, errors.New("empty address or newline")
	}
	address, err := mail.ParseAddress(raw)
	if err != nil {
		return nil, err
	}
	return address, nil
}
