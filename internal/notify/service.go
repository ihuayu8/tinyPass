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

	"github.com/tinypass/tinypass/internal/store"
)

const (
	EventDeploySuccess = "deploy_success"
	EventDeployFailed  = "deploy_failed"
	EventBackupFailed  = "backup_failed"
	EventCertExpiring  = "cert_expiring"
	EventCronFailed    = "cron_failed"
	EventAlertFired    = "alert_fired"
)

// AllEvents lists every supported event subscription key.
var AllEvents = []string{
	EventDeploySuccess,
	EventDeployFailed,
	EventBackupFailed,
	EventCertExpiring,
	EventCronFailed,
	EventAlertFired,
}

// SecretConfigKeys lists channel config fields that contain credentials and should be masked in API responses.
var SecretConfigKeys = map[string]bool{
	"smtp_pass": true,
	"bot_token": true,
}

const MaskedSecretPlaceholder = "••••••••"

// Service manages global notification channels and dispatches system/alert notifications.
type Service struct {
	store      *store.Store
	client     *http.Client
	logger     *slog.Logger
	smtpSender func(ctx context.Context, cfg map[string]string, title, body string) error
}

func NewService(st *store.Store, logger *slog.Logger) *Service {
	svc := &Service{
		store:  st,
		client: &http.Client{Timeout: 10 * time.Second},
		logger: logger,
	}
	svc.smtpSender = svc.sendSMTP
	return svc
}

// MaskChannel returns a copy of ch with sensitive config fields redacted for API output.
func MaskChannel(ch store.NotificationChannel) store.NotificationChannel {
	out := ch
	out.Config = make(map[string]string, len(ch.Config))
	for k, v := range ch.Config {
		if SecretConfigKeys[k] && v != "" {
			out.Config[k] = MaskedSecretPlaceholder
		} else {
			out.Config[k] = v
		}
	}
	return out
}

// MergeMaskedConfig preserves existing secret fields when an update submits blank or masked placeholders.
func MergeMaskedConfig(existing, incoming map[string]string) map[string]string {
	merged := make(map[string]string, len(incoming))
	for k, v := range incoming {
		v = strings.TrimSpace(v)
		if SecretConfigKeys[k] && (v == "" || v == MaskedSecretPlaceholder) {
			if prev, ok := existing[k]; ok {
				merged[k] = prev
			}
			continue
		}
		merged[k] = v
	}
	return merged
}

// DispatchEvent sends a notification to every enabled channel subscribed to eventType (or "*").
func (s *Service) DispatchEvent(ctx context.Context, eventType, title, body, severity string) {
	s.DispatchEventExcluding(ctx, eventType, "", title, body, severity)
}

// DispatchEventExcluding sends a notification to all enabled subscribers except excludeChannelID.
func (s *Service) DispatchEventExcluding(ctx context.Context, eventType, excludeChannelID, title, body, severity string) {
	if s == nil || s.store == nil {
		return
	}
	channels, err := s.store.ListNotificationChannels(ctx)
	if err != nil {
		return
	}
	for _, ch := range channels {
		if !ch.Enabled || (excludeChannelID != "" && ch.ID == excludeChannelID) {
			continue
		}
		if !channelSubscribes(ch.Events, eventType) {
			continue
		}
		channel := ch
		go func() {
			sendCtx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
			defer cancel()
			if err := s.SendToChannel(sendCtx, channel, title, body, severity); err != nil && s.logger != nil {
				s.logger.Warn("notification dispatch failed",
					"channel_id", channel.ID, "channel", channel.Name, "type", channel.Type, "event", eventType, "err", err)
			}
		}()
	}
}

// DispatchByChannelID sends a notification directly to a specific configured channel.
func (s *Service) DispatchByChannelID(ctx context.Context, channelID, title, body, severity string) error {
	if s == nil || s.store == nil || strings.TrimSpace(channelID) == "" {
		return nil
	}
	ch, err := s.store.GetNotificationChannelByID(ctx, channelID)
	if err != nil {
		return err
	}
	if !ch.Enabled {
		return nil
	}
	return s.SendToChannel(ctx, *ch, title, body, severity)
}

// TestChannel sends a test message through the provided channel config and returns any delivery error.
func (s *Service) TestChannel(ctx context.Context, ch store.NotificationChannel) error {
	title := "tinyPass 通知渠道测试"
	body := fmt.Sprintf("这是一条来自 tinyPass 的测试通知（渠道：%s / %s），时间：%s。",
		ch.Name, ch.Type, time.Now().Format("2006-01-02 15:04:05"))
	return s.SendToChannel(ctx, ch, title, body, "info")
}

// SendToChannel delivers a notification message to the given channel type.
func (s *Service) SendToChannel(ctx context.Context, ch store.NotificationChannel, title, body, severity string) error {
	if severity == "" {
		severity = "info"
	}
	cfg := ch.Config
	switch strings.ToLower(strings.TrimSpace(ch.Type)) {
	case "feishu":
		url := strings.TrimSpace(cfg["webhook_url"])
		if url == "" {
			return errors.New("webhook_url is required for feishu")
		}
		payload := map[string]any{
			"msg_type": "text",
			"content": map[string]string{
				"text": fmt.Sprintf("[%s] %s\n%s", strings.ToUpper(severity), title, body),
			},
		}
		return s.postJSON(ctx, url, payload)

	case "dingtalk":
		url := strings.TrimSpace(cfg["webhook_url"])
		if url == "" {
			return errors.New("webhook_url is required for dingtalk")
		}
		payload := map[string]any{
			"msgtype": "markdown",
			"markdown": map[string]string{
				"title": title,
				"text":  fmt.Sprintf("### [%s] %s\n\n%s", strings.ToUpper(severity), title, body),
			},
		}
		return s.postJSON(ctx, url, payload)

	case "wecom":
		url := strings.TrimSpace(cfg["webhook_url"])
		if url == "" {
			return errors.New("webhook_url is required for wecom")
		}
		payload := map[string]any{
			"msgtype": "markdown",
			"markdown": map[string]string{
				"content": fmt.Sprintf("**[%s] %s**\n%s", strings.ToUpper(severity), title, body),
			},
		}
		return s.postJSON(ctx, url, payload)

	case "slack":
		url := strings.TrimSpace(cfg["webhook_url"])
		if url == "" {
			return errors.New("webhook_url is required for slack")
		}
		payload := map[string]any{
			"text": fmt.Sprintf("*[%s] %s*\n%s", strings.ToUpper(severity), title, body),
		}
		return s.postJSON(ctx, url, payload)

	case "discord":
		url := strings.TrimSpace(cfg["webhook_url"])
		if url == "" {
			return errors.New("webhook_url is required for discord")
		}
		payload := map[string]any{
			"content": fmt.Sprintf("**[%s] %s**\n%s", strings.ToUpper(severity), title, body),
		}
		return s.postJSON(ctx, url, payload)

	case "telegram":
		botToken := strings.TrimSpace(cfg["bot_token"])
		chatID := strings.TrimSpace(cfg["chat_id"])
		if botToken == "" || chatID == "" {
			return errors.New("bot_token and chat_id are required for telegram")
		}
		apiBase := strings.TrimRight(strings.TrimSpace(cfg["api_base"]), "/")
		if apiBase == "" {
			apiBase = "https://api.telegram.org"
		}
		url := fmt.Sprintf("%s/bot%s/sendMessage", apiBase, botToken)
		payload := map[string]any{
			"chat_id": chatID,
			"text":    fmt.Sprintf("[%s] %s\n\n%s", strings.ToUpper(severity), title, body),
		}
		return s.postJSON(ctx, url, payload)

	case "email":
		if s.smtpSender == nil {
			return errors.New("smtp sender unavailable")
		}
		return s.smtpSender(ctx, cfg, fmt.Sprintf("[tinyPass %s] %s", strings.ToUpper(severity), title), body)

	case "webhook", "":
		url := strings.TrimSpace(cfg["webhook_url"])
		if url == "" {
			return errors.New("webhook_url is required")
		}
		payload := map[string]any{
			"source":   "tinypass",
			"severity": severity,
			"title":    title,
			"message":  body,
			"ts_sec":   time.Now().Unix(),
		}
		return s.postJSON(ctx, url, payload)

	default:
		return fmt.Errorf("unsupported notification channel type %q", ch.Type)
	}
}

func (s *Service) postJSON(ctx context.Context, targetURL string, payload any) error {
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	return nil
}

func (s *Service) sendSMTP(ctx context.Context, cfg map[string]string, subject, body string) error {
	host := strings.TrimSpace(cfg["smtp_host"])
	port := strings.TrimSpace(cfg["smtp_port"])
	user := strings.TrimSpace(cfg["smtp_user"])
	pass := cfg["smtp_pass"]
	from := strings.TrimSpace(cfg["from"])
	toRaw := strings.TrimSpace(cfg["to"])
	if host == "" || toRaw == "" {
		return errors.New("smtp_host and to are required for email")
	}
	if port == "" {
		port = "587"
	}
	if from == "" {
		from = user
	}
	if from == "" {
		return errors.New("from (or smtp_user) is required for email")
	}

	var recipients []string
	for _, r := range strings.Split(toRaw, ",") {
		if addr := strings.TrimSpace(r); addr != "" {
			recipients = append(recipients, addr)
		}
	}
	if len(recipients) == 0 {
		return errors.New("at least one recipient email is required")
	}

	addr := net.JoinHostPort(host, port)
	msg := strings.Join([]string{
		"From: " + from,
		"To: " + strings.Join(recipients, ", "),
		"Subject: " + subject,
		"MIME-Version: 1.0",
		"Content-Type: text/plain; charset=UTF-8",
		"",
		body,
	}, "\r\n")

	dialer := &net.Dialer{Timeout: 8 * time.Second}
	tlsCfg := &tls.Config{ServerName: host}

	var client *smtp.Client
	if port == "465" || strings.EqualFold(cfg["use_tls"], "true") {
		conn, err := tls.DialWithDialer(dialer, "tcp", addr, tlsCfg)
		if err != nil {
			return fmt.Errorf("smtp tls dial: %w", err)
		}
		client, err = smtp.NewClient(conn, host)
		if err != nil {
			_ = conn.Close()
			return fmt.Errorf("smtp client init: %w", err)
		}
	} else {
		conn, err := dialer.DialContext(ctx, "tcp", addr)
		if err != nil {
			return fmt.Errorf("smtp dial: %w", err)
		}
		client, err = smtp.NewClient(conn, host)
		if err != nil {
			_ = conn.Close()
			return fmt.Errorf("smtp client init: %w", err)
		}
		if ok, _ := client.Extension("STARTTLS"); ok {
			if err := client.StartTLS(tlsCfg); err != nil {
				_ = client.Close()
				return fmt.Errorf("smtp starttls: %w", err)
			}
		}
	}
	defer client.Close()

	if user != "" {
		auth := smtp.PlainAuth("", user, pass, host)
		if err := client.Auth(auth); err != nil {
			return fmt.Errorf("smtp auth: %w", err)
		}
	}
	if err := client.Mail(from); err != nil {
		return fmt.Errorf("smtp mail from: %w", err)
	}
	for _, rcpt := range recipients {
		if err := client.Rcpt(rcpt); err != nil {
			return fmt.Errorf("smtp rcpt %s: %w", rcpt, err)
		}
	}
	w, err := client.Data()
	if err != nil {
		return fmt.Errorf("smtp data: %w", err)
	}
	if _, err := w.Write([]byte(msg)); err != nil {
		_ = w.Close()
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return client.Quit()
}

func channelSubscribes(events []string, eventType string) bool {
	for _, e := range events {
		if e == "*" || strings.EqualFold(strings.TrimSpace(e), eventType) {
			return true
		}
	}
	return false
}
