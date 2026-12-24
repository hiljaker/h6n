// Package notify delivers incident notifications to the channels supported by h6n.
package notify

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/smtp"
	"strings"
	"time"
)

// Dispatcher sends one notification to one channel.
type Dispatcher struct {
	Client          *http.Client
	Logger          *slog.Logger
	TelegramBaseURL string
	SMTPDialTimeout time.Duration
}

// NewDispatcher returns a dispatcher with sensible timeouts.
func NewDispatcher(logger *slog.Logger) *Dispatcher {
	return &Dispatcher{
		Client:          &http.Client{Timeout: 10 * time.Second},
		Logger:          logger,
		TelegramBaseURL: "https://api.telegram.org",
		SMTPDialTimeout: 10 * time.Second,
	}
}

// Message is the rendered notification input for a channel.
type Message struct {
	ChannelName string
	ChannelType string
	Config      json.RawMessage
	Secret      string
	Workspace   string
	Service     string
	Summary     string
	Severity    string
	Status      string
	TriggeredAt time.Time
	TargetName  string
	TargetEmail string
	AckURL      string
}

// Text returns the plain-text notification body shared by channels.
func (m Message) Text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "[h6n] %s: %s\n", strings.ToUpper(m.Severity), m.Summary)
	fmt.Fprintf(&b, "Service: %s\n", m.Service)
	fmt.Fprintf(&b, "Status: %s\n", m.Status)
	fmt.Fprintf(&b, "Triggered: %s\n", m.TriggeredAt.UTC().Format("2006-01-02 15:04:05 UTC"))
	if m.TargetName != "" || m.TargetEmail != "" {
		name := m.TargetName
		if m.TargetEmail != "" && !strings.Contains(name, m.TargetEmail) {
			name = strings.TrimSpace(name + " <" + m.TargetEmail + ">")
		}
		fmt.Fprintf(&b, "On-call: %s\n", name)
	}
	if m.AckURL != "" {
		fmt.Fprintf(&b, "Acknowledge or resolve: %s\n", m.AckURL)
	}
	return b.String()
}

// Send dispatches the message based on channel type.
func (d *Dispatcher) Send(ctx context.Context, m Message) error {
	switch m.ChannelType {
	case "log":
		d.Logger.Info("notification (log channel)", "channel", m.ChannelName, "summary", m.Summary, "severity", m.Severity, "service", m.Service)
		return nil
	case "telegram":
		return d.sendTelegram(ctx, m)
	case "slack":
		return d.sendSlack(ctx, m)
	case "discord":
		return d.sendDiscord(ctx, m)
	case "webhook":
		return d.sendWebhook(ctx, m)
	case "smtp":
		return d.sendSMTP(ctx, m)
	default:
		return fmt.Errorf("unsupported channel type %q", m.ChannelType)
	}
}

func configString(cfg json.RawMessage, key string) string {
	var m map[string]any
	if err := json.Unmarshal(cfg, &m); err != nil {
		return ""
	}
	switch v := m[key].(type) {
	case string:
		return strings.TrimSpace(v)
	case float64:
		return fmt.Sprintf("%.0f", v)
	case json.Number:
		return v.String()
	default:
		return ""
	}
}

func (d *Dispatcher) postJSON(ctx context.Context, url string, payload any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode payload: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "h6n/1.0")
	resp, err := d.Client.Do(req)
	if err != nil {
		return fmt.Errorf("send request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		bodyErr, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		msg := strings.TrimSpace(string(bodyErr))
		if msg != "" {
			msg = ": " + msg
		}
		return fmt.Errorf("%s returned HTTP %d%s", hostOnly(url), resp.StatusCode, msg)
	}
	return nil
}

func hostOnly(rawURL string) string {
	u := strings.SplitN(rawURL, "://", 2)
	if len(u) == 2 {
		host := strings.SplitN(u[1], "/", 2)[0]
		return u[0] + "://" + host
	}
	return "endpoint"
}

func (d *Dispatcher) sendTelegram(ctx context.Context, m Message) error {
	token := strings.TrimSpace(m.Secret)
	chatID := configString(m.Config, "chat_id")
	if token == "" || chatID == "" {
		return errors.New("telegram channel requires chat_id and bot token")
	}
	payload := map[string]any{
		"chat_id":                  chatID,
		"text":                     m.Text(),
		"disable_web_page_preview": true,
	}
	if m.AckURL != "" {
		button := map[string]any{"text": "Acknowledge / view incident", "url": m.AckURL}
		payload["reply_markup"] = map[string]any{"inline_keyboard": [][]map[string]any{{button}}}
	}
	base := strings.TrimRight(d.TelegramBaseURL, "/")
	if base == "" {
		base = "https://api.telegram.org"
	}
	if err := d.postJSON(ctx, base+"/bot"+token+"/sendMessage", payload); err != nil {
		return fmt.Errorf("telegram: %w", err)
	}
	return nil
}

func (d *Dispatcher) sendSlack(ctx context.Context, m Message) error {
	url := strings.TrimSpace(m.Secret)
	if url == "" {
		return errors.New("slack channel requires a webhook URL")
	}
	blocks := []any{
		map[string]any{"type": "section", "text": map[string]any{"type": "mrkdwn", "text": "```" + m.Text() + "```"}},
	}
	if m.AckURL != "" {
		blocks = append(blocks, map[string]any{
			"type": "actions",
			"elements": []any{
				map[string]any{"type": "button", "text": map[string]any{"type": "plain_text", "text": "Acknowledge / view"}, "url": m.AckURL, "style": "danger"},
			},
		})
	}
	if err := d.postJSON(ctx, url, map[string]any{"text": m.Text(), "blocks": blocks}); err != nil {
		return fmt.Errorf("slack: %w", err)
	}
	return nil
}

func (d *Dispatcher) sendDiscord(ctx context.Context, m Message) error {
	url := strings.TrimSpace(m.Secret)
	if url == "" {
		return errors.New("discord channel requires a webhook URL")
	}
	if err := d.postJSON(ctx, url, map[string]any{"content": m.Text()}); err != nil {
		return fmt.Errorf("discord: %w", err)
	}
	return nil
}

func (d *Dispatcher) sendWebhook(ctx context.Context, m Message) error {
	url := strings.TrimSpace(m.Secret)
	if url == "" {
		return errors.New("webhook channel requires a URL")
	}
	payload := map[string]any{
		"event":        "incident.notification",
		"workspace":    m.Workspace,
		"service":      m.Service,
		"summary":      m.Summary,
		"severity":     m.Severity,
		"status":       m.Status,
		"triggered_at": m.TriggeredAt.UTC().Format(time.RFC3339),
		"target_name":  m.TargetName,
		"target_email": m.TargetEmail,
		"ack_url":      m.AckURL,
		"text":         m.Text(),
	}
	if err := d.postJSON(ctx, url, payload); err != nil {
		return fmt.Errorf("webhook: %w", err)
	}
	return nil
}

func (d *Dispatcher) sendSMTP(ctx context.Context, m Message) error {
	host := configString(m.Config, "host")
	port := configString(m.Config, "port")
	if port == "" {
		port = "587"
	}
	from := configString(m.Config, "from")
	toRaw := configString(m.Config, "to")
	username := configString(m.Config, "username")
	tlsMode := strings.ToLower(configString(m.Config, "tls"))
	if host == "" || from == "" || toRaw == "" {
		return errors.New("smtp channel requires host, from, and to")
	}
	recipients := []string{}
	for _, r := range strings.Split(toRaw, ",") {
		if r = strings.TrimSpace(r); r != "" {
			recipients = append(recipients, r)
		}
	}
	if len(recipients) == 0 {
		return errors.New("smtp channel has no recipients")
	}
	addr := net.JoinHostPort(host, port)
	subject := fmt.Sprintf("[h6n] %s %s: %s", strings.ToUpper(m.Severity), m.Status, m.Summary)
	if len(subject) > 180 {
		subject = subject[:180]
	}
	var msg bytes.Buffer
	fmt.Fprintf(&msg, "From: %s\r\nTo: %s\r\nSubject: %s\r\nDate: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n%s",
		from, strings.Join(recipients, ", "), sanitizeHeader(subject), time.Now().UTC().Format(time.RFC1123Z), m.Text())

	dialer := &net.Dialer{Timeout: d.SMTPDialTimeout}
	var conn net.Conn
	var err error
	if tlsMode == "tls" {
		conn, err = tls.DialWithDialer(dialer, "tcp", addr, &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12})
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("smtp dial: %w", err)
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	}
	c, err := smtp.NewClient(conn, host)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("smtp hello: %w", err)
	}
	defer func() { _ = c.Close() }()
	if tlsMode == "starttls" || tlsMode == "" {
		if ok, _ := c.Extension("STARTTLS"); ok {
			if err := c.StartTLS(&tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}); err != nil {
				return fmt.Errorf("smtp starttls: %w", err)
			}
		} else if tlsMode == "starttls" {
			return errors.New("smtp server does not support STARTTLS")
		}
	}
	if username != "" {
		if err := c.Auth(smtp.PlainAuth("", username, m.Secret, host)); err != nil {
			return fmt.Errorf("smtp auth: %w", err)
		}
	}
	if err := c.Mail(from); err != nil {
		return fmt.Errorf("smtp mail from: %w", err)
	}
	for _, rcpt := range recipients {
		if err := c.Rcpt(rcpt); err != nil {
			return fmt.Errorf("smtp rcpt: %w", err)
		}
	}
	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("smtp data: %w", err)
	}
	if _, err := w.Write(msg.Bytes()); err != nil {
		return fmt.Errorf("smtp write: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("smtp close data: %w", err)
	}
	return c.Quit()
}

func sanitizeHeader(s string) string {
	return strings.NewReplacer("\r", " ", "\n", " ").Replace(s)
}

var _ = context.Background
