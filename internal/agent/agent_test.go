package agent

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/tinypass/tinypass/internal/hub"
)

func TestHandleCommandUnknownTypeRepliesImmediately(t *testing.T) {
	r := &Runner{
		version: "0.5.0-test",
		logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	}

	var sent []hub.Envelope
	send := func(env hub.Envelope) error {
		sent = append(sent, env)
		return nil
	}

	r.handleCommand(context.Background(), hub.Envelope{
		Type:      "future_command",
		RequestID: "req-123",
	}, send)

	if len(sent) != 1 {
		t.Fatalf("expected 1 reply envelope, got %d", len(sent))
	}
	if sent[0].Type != hub.MsgCommandResult || sent[0].RequestID != "req-123" {
		t.Fatalf("unexpected envelope header: %+v", sent[0])
	}
	var res hub.CommandResultPayload
	if err := json.Unmarshal(sent[0].Payload, &res); err != nil {
		t.Fatalf("unmarshal result: %v", err)
	}
	if res.OK || !strings.Contains(res.Error, "does not support command") {
		t.Fatalf("unexpected command result: %+v", res)
	}

	// One-way notifications without RequestID should not emit a command_result.
	sent = nil
	r.handleCommand(context.Background(), hub.Envelope{Type: "future_notification"}, send)
	if len(sent) != 0 {
		t.Fatalf("expected no reply for notification without request_id, got %d", len(sent))
	}
}

func TestHandleCommandPingRepliesOK(t *testing.T) {
	r := &Runner{
		version: "0.5.0-test",
		logger:  slog.New(slog.NewTextHandler(io.Discard, nil)),
	}

	var sent []hub.Envelope
	r.handleCommand(context.Background(), hub.Envelope{
		Type:      hub.MsgPing,
		RequestID: "ping-1",
	}, func(env hub.Envelope) error {
		sent = append(sent, env)
		return nil
	})

	if len(sent) != 1 {
		t.Fatalf("expected 1 ping reply, got %d", len(sent))
	}
	var res hub.CommandResultPayload
	if err := json.Unmarshal(sent[0].Payload, &res); err != nil {
		t.Fatalf("unmarshal ping result: %v", err)
	}
	if !res.OK {
		t.Fatalf("expected OK=true for ping, got %+v", res)
	}
}
