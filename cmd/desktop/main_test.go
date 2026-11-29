package main

import (
	"testing"
	"time"
)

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
