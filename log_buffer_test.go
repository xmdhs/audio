package main

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestLogBufferWriteAndFilter(t *testing.T) {
	changes := 0
	buf := newLogBuffer(func() { changes++ })
	buf.now = func() time.Time { return time.Date(2026, 12, 21, 1, 2, 3, 0, time.UTC) }

	// Split writes across chunks and verify CRLF handling
	_, _ = buf.Write([]byte("客户端已连接 [Android 192.168.1.5:1234]"))
	if changes != 0 {
		t.Fatalf("expected no change before newline, got %d", changes)
	}
	_, _ = buf.Write([]byte(" mode=low\r\n[UDP] 收=200 丢=0\n[驱动错误] timeout\n"))
	if changes != 1 {
		t.Fatalf("expected 1 batched change, got %d", changes)
	}

	all, shown, total, errs := buf.Snapshot(logFilterAll)
	if shown != 3 || total != 3 || errs != 1 {
		t.Fatalf("unexpected all stats: shown=%d total=%d errs=%d", shown, total, errs)
	}
	if !strings.Contains(all, "[01:02:03] [UDP] 收=200 丢=0") {
		t.Fatalf("missing diagnostic line in all snapshot: %q", all)
	}

	ev, shown, total, errs := buf.Snapshot(logFilterEvents)
	if shown != 2 || total != 3 || errs != 1 {
		t.Fatalf("unexpected events stats: shown=%d total=%d errs=%d", shown, total, errs)
	}
	if strings.Contains(ev, "[UDP]") {
		t.Fatalf("diagnostic line should be filtered in events view: %q", ev)
	}

	errText, shown, total, errs := buf.Snapshot(logFilterErrors)
	if shown != 1 || total != 3 || errs != 1 || !strings.Contains(errText, "[驱动错误]") {
		t.Fatalf("unexpected error filter result: shown=%d total=%d errs=%d text=%q", shown, total, errs, errText)
	}
}

func TestLogBufferCapAndClear(t *testing.T) {
	buf := newLogBuffer(nil)
	for i := range maxLogLines + 25 {
		buf.AppendLine(fmt.Sprintf("line %d", i))
	}
	text, shown, total, _ := buf.Snapshot(logFilterAll)
	if shown != maxLogLines || total != maxLogLines {
		t.Fatalf("expected %d lines, got shown=%d total=%d", maxLogLines, shown, total)
	}
	if strings.Contains(text, "line 0\n") || !strings.Contains(text, fmt.Sprintf("line %d", maxLogLines+24)) {
		t.Fatalf("ring truncation kept wrong lines")
	}

	buf.Clear()
	if text, shown, total, errs := buf.Snapshot(logFilterAll); text != "" || shown != 0 || total != 0 || errs != 0 {
		t.Fatalf("expected empty after clear, got shown=%d total=%d errs=%d", shown, total, errs)
	}
}

func TestConfigDefaultPort(t *testing.T) {
	cfg := defaultServerConfig()
	if cfg.Port != 28443 {
		t.Fatalf("expected default port 28443, got %d", cfg.Port)
	}
	if err := cfg.validate(); err != nil {
		t.Fatalf("unexpected validate error: %v", err)
	}
}
