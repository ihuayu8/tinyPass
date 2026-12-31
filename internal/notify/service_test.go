package notify

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tinypass/tinypass/internal/crypto"
	"github.com/tinypass/tinypass/internal/store"
)

func TestSendToChannels(t *testing.T) {
	var mu sync.Mutex
	var received []struct {
		path string
		body map[string]any
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		mu.Lock()
		received = append(received, struct {
			path string
			body map[string]any
		}{path: r.URL.Path, body: m})
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer ts.Close()

	svc := NewService(nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx := context.Background()

	cases := []store.NotificationChannel{
		{Name: "wecom", Type: "wecom", Config: map[string]string{"webhook_url": ts.URL + "/wecom"}},
		{Name: "feishu", Type: "feishu", Config: map[string]string{"webhook_url": ts.URL + "/feishu"}},
		{Name: "dingtalk", Type: "dingtalk", Config: map[string]string{"webhook_url": ts.URL + "/dingtalk"}},
		{Name: "slack", Type: "slack", Config: map[string]string{"webhook_url": ts.URL + "/slack"}},
		{Name: "discord", Type: "discord", Config: map[string]string{"webhook_url": ts.URL + "/discord"}},
		{Name: "webhook", Type: "webhook", Config: map[string]string{"webhook_url": ts.URL + "/webhook"}},
		{Name: "tg", Type: "telegram", Config: map[string]string{"bot_token": "tok123", "chat_id": "999", "api_base": ts.URL}},
	}
	for _, ch := range cases {
		if err := svc.SendToChannel(ctx, ch, "Title", "Body text", "critical"); err != nil {
			t.Fatalf("channel %s failed: %v", ch.Type, err)
		}
	}

	if len(received) != len(cases) {
		t.Fatalf("expected %d webhook calls, got %d", len(cases), len(received))
	}
	if received[0].body["msgtype"] != "markdown" {
		t.Fatalf("expected wecom markdown payload, got %#v", received[0].body)
	}
	if received[1].body["msg_type"] != "text" {
		t.Fatalf("expected feishu text payload, got %#v", received[1].body)
	}
	if received[6].path != "/bottok123/sendMessage" || received[6].body["chat_id"] != "999" {
		t.Fatalf("unexpected telegram call: path=%s body=%#v", received[6].path, received[6].body)
	}

	// Test SMTP email hook
	var gotSubject string
	svc.smtpSender = func(_ context.Context, cfg map[string]string, subject, body string) error {
		gotSubject = subject
		if cfg["to"] != "ops@example.com" {
			t.Fatalf("unexpected recipient: %q", cfg["to"])
		}
		return nil
	}
	if err := svc.SendToChannel(ctx, store.NotificationChannel{
		Name:   "smtp",
		Type:   "email",
		Config: map[string]string{"smtp_host": "smtp.example.com", "to": "ops@example.com"},
	}, "Backup Failed", "disk full", "critical"); err != nil {
		t.Fatalf("email send failed: %v", err)
	}
	if !strings.Contains(gotSubject, "Backup Failed") {
		t.Fatalf("unexpected email subject: %q", gotSubject)
	}
}

func TestMaskAndMergeConfig(t *testing.T) {
	ch := store.NotificationChannel{
		Name: "mail",
		Type: "email",
		Config: map[string]string{
			"smtp_host": "smtp.qq.com",
			"smtp_pass": "super-secret",
			"bot_token": "tg-secret",
		},
	}
	masked := MaskChannel(ch)
	if masked.Config["smtp_pass"] != MaskedSecretPlaceholder || masked.Config["bot_token"] != MaskedSecretPlaceholder {
		t.Fatalf("expected secrets to be masked, got %#v", masked.Config)
	}
	if masked.Config["smtp_host"] != "smtp.qq.com" {
		t.Fatalf("non-secret field altered: %#v", masked.Config)
	}

	merged := MergeMaskedConfig(ch.Config, map[string]string{
		"smtp_host": "smtp.163.com",
		"smtp_pass": MaskedSecretPlaceholder,
		"bot_token": "",
	})
	if merged["smtp_pass"] != "super-secret" || merged["bot_token"] != "tg-secret" || merged["smtp_host"] != "smtp.163.com" {
		t.Fatalf("unexpected merged config: %#v", merged)
	}
}

func TestDispatchEventFiltersSubscribers(t *testing.T) {
	dir := t.TempDir()
	cipher, err := crypto.NewCipher("test-secret-key-0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open("", dir, cipher)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	var mu sync.Mutex
	hits := map[string]int{}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits[r.URL.Path]++
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()

	ctx := context.Background()
	ch1 := &store.NotificationChannel{
		Name:    "deploy-ch",
		Type:    "webhook",
		Config:  map[string]string{"webhook_url": ts.URL + "/ch1"},
		Events:  []string{EventDeployFailed, EventBackupFailed},
		Enabled: true,
	}
	ch2 := &store.NotificationChannel{
		Name:    "disabled-ch",
		Type:    "webhook",
		Config:  map[string]string{"webhook_url": ts.URL + "/ch2"},
		Events:  []string{EventDeployFailed},
		Enabled: false,
	}
	if err := st.CreateNotificationChannel(ctx, ch1); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateNotificationChannel(ctx, ch2); err != nil {
		t.Fatal(err)
	}

	svc := NewService(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	svc.DispatchEvent(ctx, EventDeployFailed, "Deploy failed", "oom", "critical")
	svc.DispatchEventExcluding(ctx, EventBackupFailed, ch1.ID, "Excluded", "should skip", "critical")

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		c1 := hits["/ch1"]
		mu.Unlock()
		if c1 >= 1 {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)

	mu.Lock()
	defer mu.Unlock()
	if hits["/ch1"] != 1 {
		t.Fatalf("expected /ch1 to be called once, got %d", hits["/ch1"])
	}
	if hits["/ch2"] != 0 {
		t.Fatalf("expected disabled /ch2 not to be called, got %d", hits["/ch2"])
	}
}
