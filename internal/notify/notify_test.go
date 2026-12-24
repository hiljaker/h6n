package notify

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func testDispatcher(base string) *Dispatcher {
	return &Dispatcher{
		Client:          &http.Client{Timeout: 5 * time.Second},
		Logger:          slog.New(slog.NewTextHandler(io.Discard, nil)),
		TelegramBaseURL: base,
	}
}

func testMessage(channelType, secret string) Message {
	return Message{
		ChannelName: "test", ChannelType: channelType, Config: json.RawMessage(`{}`), Secret: secret,
		Workspace: "ws", Service: "api", Summary: "Latency high", Severity: "critical", Status: "open",
		TriggeredAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), TargetName: "Alice", TargetEmail: "alice@example.test",
		AckURL: "https://h6n.example/ack/token123",
	}
}

func TestTextContainsActionLink(t *testing.T) {
	t.Parallel()
	got := testMessage("log", "").Text()
	for _, want := range []string{"CRITICAL", "Latency high", "api", "On-call: Alice <alice@example.test>", "https://h6n.example/ack/token123"} {
		if !strings.Contains(got, want) {
			t.Fatalf("text missing %q:\n%s", want, got)
		}
	}
}

func TestWebhookChannels(t *testing.T) {
	t.Parallel()
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		if ct := r.Header.Get("Content-Type"); ct != "application/json" {
			t.Errorf("content-type = %q", ct)
		}
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &got)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	tests := []struct {
		name     string
		typ      string
		checkKey string
	}{
		{"generic webhook", "webhook", "ack_url"},
		{"slack webhook", "slack", "blocks"},
		{"discord webhook", "discord", "content"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got = nil
			d := testDispatcher("")
			if err := d.Send(context.Background(), testMessage(tt.typ, srv.URL)); err != nil {
				t.Fatal(err)
			}
			if _, ok := got[tt.checkKey]; !ok {
				t.Fatalf("payload missing %q: %v", tt.checkKey, got)
			}
		})
	}
}

func TestTelegramInlineButton(t *testing.T) {
	t.Parallel()
	var got map[string]any
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &got)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()
	d := testDispatcher(srv.URL)
	msg := testMessage("telegram", "123:secret-token")
	msg.Config = json.RawMessage(`{"chat_id":"-100123"}`)
	if err := d.Send(context.Background(), msg); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/bot123:secret-token/sendMessage" {
		t.Fatalf("telegram path = %q", gotPath)
	}
	if got["chat_id"] != "-100123" {
		t.Fatalf("chat_id = %v", got["chat_id"])
	}
	markup, ok := got["reply_markup"].(map[string]any)
	if !ok {
		t.Fatalf("missing reply_markup: %v", got)
	}
	rows, ok := markup["inline_keyboard"].([]any)
	if !ok || len(rows) != 1 {
		t.Fatalf("inline_keyboard malformed: %v", markup)
	}
	text, _ := json.Marshal(rows)
	if !strings.Contains(string(text), "https://h6n.example/ack/token123") {
		t.Fatalf("inline button missing ack URL: %s", text)
	}
}

func TestChannelValidationErrors(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		msg  Message
	}{
		{"telegram missing chat", Message{ChannelType: "telegram", Secret: "token", Config: json.RawMessage(`{}`)}},
		{"telegram missing token", Message{ChannelType: "telegram", Config: json.RawMessage(`{"chat_id":"1"}`)}},
		{"slack missing url", Message{ChannelType: "slack"}},
		{"discord missing url", Message{ChannelType: "discord"}},
		{"webhook missing url", Message{ChannelType: "webhook"}},
		{"unknown type", Message{ChannelType: "carrier-pigeon"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			d := testDispatcher("http://127.0.0.1:1")
			if err := d.Send(context.Background(), tt.msg); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}

func TestHTTPFailureReturnsErrorWithoutSecret(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "bad token", http.StatusUnauthorized)
	}))
	defer srv.Close()
	d := testDispatcher("")
	msg := testMessage("slack", srv.URL+"/services/T000/B000/very-secret-path")
	err := d.Send(context.Background(), msg)
	if err == nil {
		t.Fatal("expected error for HTTP 401")
	}
	if strings.Contains(err.Error(), "very-secret-path") {
		t.Fatalf("error leaks webhook secret: %v", err)
	}
}
