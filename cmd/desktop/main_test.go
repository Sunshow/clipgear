package main

import (
	"bytes"
	"errors"
	"io/fs"
	"testing"
	"time"

	"clipgear"
)

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) {
	return 0, errors.New("invalid console handle")
}

func TestResilientLogWriter_WritesToPrimaryWhenStderrHandleInvalid(t *testing.T) {
	var buf bytes.Buffer
	w := &resilientLogWriter{
		primary: &buf,
		mirror:  failingWriter{},
	}
	n, err := w.Write([]byte("hello windowsgui log\n"))
	if err != nil || n != len("hello windowsgui log\n") {
		t.Fatalf("Write() = (%d, %v), want (%d, nil)", n, err, len("hello windowsgui log\n"))
	}
	if buf.String() != "hello windowsgui log\n" {
		t.Fatalf("expected primary buffer to receive log line, got %q", buf.String())
	}
}

func TestEmbeddedFrontendDistAvailable(t *testing.T) {
	frontendFS, err := clipgear.FrontendDistFS()
	if err != nil {
		t.Fatalf("FrontendDistFS() error = %v", err)
	}
	raw, err := fs.ReadFile(frontendFS, "index.html")
	if err != nil || len(raw) == 0 {
		t.Fatalf("expected non-empty embedded index.html, err=%v", err)
	}
}

func TestWaitWithTimeout(t *testing.T) {
	if !waitWithTimeout(func() {}, 200*time.Millisecond) {
		t.Fatal("expected immediate function to complete before timeout")
	}

	blockCh := make(chan struct{})
	defer close(blockCh)

	start := time.Now()
	ok := waitWithTimeout(func() {
		<-blockCh
	}, 40*time.Millisecond)
	if ok {
		t.Fatal("expected blocked function to time out and return false")
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("timeout took unexpectedly long: %v", elapsed)
	}
}

func TestParseDesktopCLIArgs_AutostartIsNonTransientDaemonNoop(t *testing.T) {
	for _, flag := range []string{"--autostart", "--daemon", "daemon"} {
		cmd, isTransient, handledExit := parseDesktopCLIArgs([]string{flag})
		if cmd != "autostart" || isTransient || handledExit {
			t.Fatalf("parseDesktopCLIArgs(%q) = (%q, %v, %v), want (\"autostart\", false, false)",
				flag, cmd, isTransient, handledExit)
		}
	}
}
