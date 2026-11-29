package main

import (
	"io/fs"
	"testing"
	"time"

	"clipgear"
)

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
