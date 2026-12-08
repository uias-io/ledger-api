// Package zlog test suite.
//
// Run all tests:
//
//	go test ./src/zlog/ -v
//
// Run only the normalizeArgs unit test:
//
//	go test ./src/zlog/ -run TestNormalizeArgs -v
//
// Run a single subtest (e.g. "string then plain value"):
//
//	go test ./src/zlog/ -run 'TestNormalizeArgs/string_then_plain_value' -v
//
// Concurrency test with the race detector:
//
//	go test ./src/zlog/ -race -run TestLogger_Concurrent -v
//
// Full run with race detector and coverage:
//
//	go test ./src/zlog/ -race -cover -v
//
// Generate an HTML coverage report:
//
//	go test ./src/zlog/ -coverprofile=coverage.out && go tool cover -html=coverage.out

package zlog

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// ---------- helpers: capture output via the custom TextHandler ----------

// captureHandler returns a *slog.Logger that writes into buf, along with buf itself.
func captureHandler(t *testing.T) (*slog.Logger, *bytes.Buffer) {
	t.Helper()
	buf := new(bytes.Buffer)
	h := NewTextHandler(buf, slog.LevelDebug)
	return slog.New(h), buf
}

// newTestLogger builds a zlog.Logger carrying request_id and writing into buf.
func newTestLogger(t *testing.T, rid string) (*Logger, *bytes.Buffer) {
	t.Helper()
	sl, buf := captureHandler(t)
	ctx := NewCtxWithReqID(context.Background(), rid)
	ctx = NewCtxWithLogger(ctx, sl, rid)
	return FromCtx(ctx), buf
}

// ---------- normalizeArgs unit tests ----------

func TestNormalizeArgs(t *testing.T) {
	errA := errors.New("boom")
	errB := errors.New("oops")
	cases := []struct {
		name    string
		args    []any
		wantMsg string
		wantKV  []any
	}{
		{"empty", nil, "", nil},
		{"single string", []any{"hello"}, "hello", nil},
		{"single error", []any{errA}, "boom", []any{"error_0", errA}},
		{"single non-string", []any{123}, "123", nil},
		{"string then plain value", []any{"database passwd: ", "mypass"}, "database passwd: mypass", nil},
		{"three strings", []any{"a", "b", "c"}, "abc", nil},
		{"msg + error", []any{"fail", errA}, "failboom", []any{"error_0", errA}},
		{"msg + kv + error", []any{"do", "uid", 7, errA}, "douid7boom", []any{"error_0", errA}},
		{"two errors", []any{"multi", errA, errB}, "multiboomoops", []any{"error_0", errA, "error_1", errB}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			gotMsg, gotKV := normalizeArgs(c.args)
			if gotMsg != c.wantMsg {
				t.Fatalf("msg: got %q, want %q", gotMsg, c.wantMsg)
			}
			if c.wantKV == nil {
				if len(gotKV) != 0 {
					t.Fatalf("kv: got %v, want empty", gotKV)
				}
				return
			}
			if len(gotKV) != len(c.wantKV) {
				t.Fatalf("kv len: got %d (%v), want %d (%v)",
					len(gotKV), gotKV, len(c.wantKV), c.wantKV)
			}
			for i := range gotKV {
				if gotKV[i] != c.wantKV[i] {
					t.Fatalf("kv[%d]: got %v, want %v", i, gotKV[i], c.wantKV[i])
				}
			}
		})
	}
}

// ---------- end-to-end: actual output format ----------

func TestLoggerOutput_DebugWithPlainValue(t *testing.T) {
	lg, buf := newTestLogger(t, "REQ-1")

	lg.Debug("database passwd: ", "mypass")

	out := buf.String()
	t.Logf("output: %s", strings.TrimSpace(out))

	// request_id must be present
	if !strings.Contains(out, "[REQ-1]") {
		t.Fatalf("missing request_id, out=%q", out)
	}
	// caller must be present
	if !strings.Contains(out, "[zlog_test.go:") {
		t.Fatalf("missing caller, out=%q", out)
	}
	// message must be correctly concatenated
	if !strings.Contains(out, "database passwd: mypass") {
		t.Fatalf("msg mismatch, out=%q", out)
	}
	// caller must not be glued onto the value
	if strings.Contains(out, "mypass_call") || strings.Contains(out, "mypass _caller") {
		t.Fatalf("caller glued to value, out=%q", out)
	}
}

func TestLoggerOutput_InfoSingleMessage(t *testing.T) {
	lg, buf := newTestLogger(t, "REQ-2")
	lg.Info("hello world")
	out := buf.String()
	if !strings.Contains(out, "hello world") {
		t.Fatalf("out=%q", out)
	}
	if strings.Contains(out, "error_") {
		t.Fatalf("unexpected error field: %q", out)
	}
}

func TestLoggerOutput_InfoError(t *testing.T) {
	lg, buf := newTestLogger(t, "REQ-3")
	lg.Info(errors.New("kaboom"))
	out := buf.String()
	t.Logf("output: %s", strings.TrimSpace(out))

	if !strings.Contains(out, "kaboom") {
		t.Fatalf("msg missing: %q", out)
	}
	// error_0 should be kept as a structured field
	if !strings.Contains(out, "error_0=kaboom") {
		t.Fatalf("error_0 missing: %q", out)
	}
}

// TestLoggerOutput_MultiArgsConcatenated verifies the pure sequential-concat
// semantics: all non-error arguments are folded into the message and no
// key=value structured fields are produced.
func TestLoggerOutput_MultiArgsConcatenated(t *testing.T) {
	lg, buf := newTestLogger(t, "REQ-4")
	lg.Info("user login", "uid", 123)
	out := buf.String()
	t.Logf("output: %s", strings.TrimSpace(out))

	if !strings.Contains(out, "user loginuid123") {
		t.Fatalf("msg mismatch: %q", out)
	}
	// no structured uid=... field under sequential-concat semantics
	if strings.Contains(out, "uid=") {
		t.Fatalf("should not have kv field: %q", out)
	}
}

func TestLoggerOutput_ErrorField(t *testing.T) {
	lg, buf := newTestLogger(t, "REQ-5")
	lg.Error("query failed", "sql", "select 1", errors.New("timeout"))
	out := buf.String()
	t.Logf("output: %s", strings.TrimSpace(out))

	// pure sequential concat: msg = "query failed"+"sql"+"select 1"+"timeout"
	if !strings.Contains(out, "query failedsqlselect 1timeout") {
		t.Fatalf("msg mismatch: %q", out)
	}
	// error is still collected as a structured field
	if !strings.Contains(out, "error_0=timeout") {
		t.Fatalf("error_0 missing: %q", out)
	}
}

func TestLoggerOutput_LevelFilter(t *testing.T) {
	buf := new(bytes.Buffer)
	h := NewTextHandler(buf, slog.LevelWarn) // only warn and above are allowed
	sl := slog.New(h)
	ctx := NewCtxWithReqID(context.Background(), "REQ-6")
	ctx = NewCtxWithLogger(ctx, sl, "REQ-6")
	lg := FromCtx(ctx)

	lg.Debug("should not appear")
	lg.Info("should not appear")
	if buf.Len() != 0 {
		t.Fatalf("debug/info should be filtered, out=%q", buf.String())
	}

	lg.Warn("warn appears")
	if !strings.Contains(buf.String(), "warn appears") {
		t.Fatalf("warn missing: %q", buf.String())
	}
}

// ---------- context / request_id ----------

func TestFromCtx_RequestID(t *testing.T) {
	lg, buf := newTestLogger(t, "RID-XYZ")
	lg.Info("hi")
	if !strings.Contains(buf.String(), "[RID-XYZ]") {
		t.Fatalf("rid missing: %q", buf.String())
	}
}

func TestFromCtx_NilCtx(t *testing.T) {
	// A nil ctx must not panic and should fall back to slog.Default().
	// Redirect the default logger into buf to keep test output clean.
	buf := new(bytes.Buffer)
	old := slog.Default()
	defer slog.SetDefault(old)
	slog.SetDefault(slog.New(NewTextHandler(buf, slog.LevelDebug)))

	lg := FromCtx(context.TODO())
	lg.Info("nil ctx ok")
	if !strings.Contains(buf.String(), "nil ctx ok") {
		t.Fatalf("out=%q", buf.String())
	}
	if !strings.Contains(buf.String(), "[-]") {
		t.Fatalf("nil ctx should have rid '-', out=%q", buf.String())
	}
}

func TestRequestIDFromCtx(t *testing.T) {
	if got := RequestIDFromCtx(context.TODO()); got != "-" {
		t.Fatalf("nil: got %q", got)
	}
	if got := RequestIDFromCtx(context.Background()); got != "-" {
		t.Fatalf("empty: got %q", got)
	}
	ctx := NewCtxWithReqID(context.Background(), "abc")
	if got := RequestIDFromCtx(ctx); got != "abc" {
		t.Fatalf("got %q", got)
	}
}

// ---------- TextHandler details ----------

func TestTextHandler_GroupedAttrs(t *testing.T) {
	buf := new(bytes.Buffer)
	h := NewTextHandler(buf, slog.LevelDebug).WithGroup("db")
	sl := slog.New(h).With("host", "127.0.0.1")
	sl.Info("connect", "port", 3306)

	out := buf.String()
	if !strings.Contains(out, "db.host=127.0.0.1") {
		t.Fatalf("group attrs missing: %q", out)
	}
	if !strings.Contains(out, "db.port=3306") {
		t.Fatalf("group kv missing: %q", out)
	}
}

func TestTextHandler_RequestIDFromCtxFallback(t *testing.T) {
	// No explicit With("request_id"); Handle must fall back to the ctx value.
	buf := new(bytes.Buffer)
	h := NewTextHandler(buf, slog.LevelDebug)
	sl := slog.New(h)

	ctx := NewCtxWithReqID(context.Background(), "FROM-CTX")
	sl.InfoContext(ctx, "fallback")

	if !strings.Contains(buf.String(), "[FROM-CTX]") {
		t.Fatalf("fallback rid missing: %q", buf.String())
	}
}

func TestTextHandler_TimeAndLevelPadding(t *testing.T) {
	buf := new(bytes.Buffer)
	h := NewTextHandler(buf, slog.LevelDebug)
	sl := slog.New(h)
	sl.Info("x")

	out := buf.String()
	// expected time layout: 2006-01-02 15:04:05 -0700
	if _, err := time.Parse("2006-01-02 15:04:05 -0700",
		strings.TrimPrefix(strings.SplitN(out, "] [", 2)[0], "[")); err != nil {
		t.Fatalf("time format invalid: %q, err=%v", out, err)
	}
	// "info" must be left-padded to 7 characters
	if !strings.Contains(out, "[info   ]") {
		t.Fatalf("level padding missing: %q", out)
	}
}

// ---------- concurrency safety ----------

func TestLogger_Concurrent(t *testing.T) {
	lg, buf := newTestLogger(t, "RID-C")
	const n = 50
	done := make(chan struct{})
	for i := 0; i < n; i++ {
		go func(i int) {
			defer func() { done <- struct{}{} }()
			lg.Info("concurrent", "i", i)
		}(i)
	}
	for i := 0; i < n; i++ {
		<-done
	}
	lines := strings.Count(strings.TrimSpace(buf.String()), "\n") + 1
	if lines != n {
		t.Fatalf("expected %d lines, got %d", n, lines)
	}
}
