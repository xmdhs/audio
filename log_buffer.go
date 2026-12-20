package main

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

const maxLogLines = 1000

type logFilter int

const (
	logFilterAll logFilter = iota
	logFilterEvents
	logFilterErrors
)

type logKind int

const (
	logKindEvent logKind = iota
	logKindDiag
	logKindError
)

type logEntry struct {
	line string
	kind logKind
}

type logBuffer struct {
	mu       sync.Mutex
	partial  string
	entries  []logEntry
	onChange func()
	now      func() time.Time
}

func newLogBuffer(onChange func()) *logBuffer {
	return &logBuffer{
		onChange: onChange,
		now:      time.Now,
	}
}

func classifyLog(msg string) logKind {
	switch {
	case strings.Contains(msg, "[驱动错误]"),
		strings.Contains(msg, "失败"),
		strings.Contains(msg, "错误"),
		strings.Contains(msg, "超时"),
		strings.Contains(msg, "异常"),
		strings.Contains(msg, "不可用"),
		strings.Contains(msg, "拒绝"),
		strings.Contains(msg, "无效"):
		return logKindError
	case strings.HasPrefix(msg, "[状态]"),
		strings.HasPrefix(msg, "[UDP]"),
		strings.HasPrefix(msg, "[浏览器]"):
		return logKindDiag
	default:
		return logKindEvent
	}
}

func (b *logBuffer) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	b.mu.Lock()
	b.partial += string(p)
	changed := false
	for {
		idx := strings.IndexByte(b.partial, '\n')
		if idx < 0 {
			break
		}
		raw := strings.TrimRight(b.partial[:idx], "\r")
		b.partial = b.partial[idx+1:]
		if b.appendLocked(raw) {
			changed = true
		}
	}
	onChange := b.onChange
	b.mu.Unlock()
	if changed && onChange != nil {
		onChange()
	}
	return len(p), nil
}

func (b *logBuffer) AppendLine(line string) {
	b.mu.Lock()
	changed := b.appendLocked(strings.TrimRight(line, "\r\n"))
	onChange := b.onChange
	b.mu.Unlock()
	if changed && onChange != nil {
		onChange()
	}
}

func (b *logBuffer) appendLocked(raw string) bool {
	msg := strings.TrimSpace(raw)
	if msg == "" {
		return false
	}
	ts := b.now().Format("15:04:05")
	entry := logEntry{
		line: fmt.Sprintf("[%s] %s", ts, msg),
		kind: classifyLog(msg),
	}
	b.entries = append(b.entries, entry)
	if len(b.entries) > maxLogLines {
		b.entries = b.entries[len(b.entries)-maxLogLines:]
	}
	return true
}

func (b *logBuffer) Clear() {
	b.mu.Lock()
	b.partial = ""
	b.entries = nil
	onChange := b.onChange
	b.mu.Unlock()
	if onChange != nil {
		onChange()
	}
}

func (b *logBuffer) Snapshot(filter logFilter) (text string, shown int, total int, errors int) {
	b.mu.Lock()
	defer b.mu.Unlock()

	total = len(b.entries)
	if total == 0 {
		return "", 0, 0, 0
	}
	var out strings.Builder
	for _, e := range b.entries {
		if e.kind == logKindError {
			errors++
		}
		switch filter {
		case logFilterEvents:
			if e.kind == logKindDiag {
				continue
			}
		case logFilterErrors:
			if e.kind != logKindError {
				continue
			}
		}
		if shown > 0 {
			out.WriteByte('\n')
		}
		out.WriteString(e.line)
		shown++
	}
	return out.String(), shown, total, errors
}
