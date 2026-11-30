package s3store_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"clipgear/internal/server/s3store"
)

func TestParseS3Endpoint_AndMinioStoreDualEndpointPresign(t *testing.T) {
	cases := []struct {
		name        string
		raw         string
		fallbackSSL bool
		wantHost    string
		wantSSL     bool
		wantErr     bool
	}{
		{
			name:        "bare hostPort with fallbackSSL false",
			raw:         "localhost:9000",
			fallbackSSL: false,
			wantHost:    "localhost:9000",
			wantSSL:     false,
		},
		{
			name:        "bare hostPort with fallbackSSL true and trailing slash",
			raw:         "s3.internal:9000/",
			fallbackSSL: true,
			wantHost:    "s3.internal:9000",
			wantSSL:     true,
		},
		{
			name:        "explicit https scheme overrides fallbackSSL false",
			raw:         "https://rustfs.example.com/",
			fallbackSSL: false,
			wantHost:    "rustfs.example.com",
			wantSSL:     true,
		},
		{
			name:        "explicit http scheme overrides fallbackSSL true",
			raw:         "http://127.0.0.1:9000/",
			fallbackSSL: true,
			wantHost:    "127.0.0.1:9000",
			wantSSL:     false,
		},
		{
			name:        "empty endpoint rejected",
			raw:         "   ",
			fallbackSSL: true,
			wantErr:     true,
		},
		{
			name:        "unsupported scheme rejected",
			raw:         "ftp://rustfs.example.com",
			fallbackSSL: true,
			wantErr:     true,
		},
		{
			name:        "non-root path rejected",
			raw:         "https://rustfs.example.com/custom/subpath",
			fallbackSSL: true,
			wantErr:     true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			host, ssl, err := s3store.ParseS3Endpoint(tc.raw, tc.fallbackSSL)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error for %q, got host=%q ssl=%v", tc.raw, host, ssl)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseS3Endpoint(%q) unexpected error: %v", tc.raw, err)
			}
			if host != tc.wantHost || ssl != tc.wantSSL {
				t.Fatalf("ParseS3Endpoint(%q, %v) = (%q, %v), want (%q, %v)",
					tc.raw, tc.fallbackSSL, host, ssl, tc.wantHost, tc.wantSSL)
			}
		})
	}

	// Verify MinioStore initializes cleanly with scheme-prefixed endpoints and signs offline against PublicEndpoint.
	ms, err := s3store.NewMinioStore(s3store.MinioConfig{
		Endpoint:       "http://localhost:9000/",
		PublicEndpoint: "https://rustfs.example.com/",
		Region:         "us-east-1",
		Bucket:         "clipgear",
		AccessKey:      "access-key",
		SecretKey:      "secret-key",
		UseSSL:         false,
		PathStyle:      true,
	})
	if err != nil {
		t.Fatalf("NewMinioStore failed: %v", err)
	}

	ctx := context.Background()
	putURL, err := ms.PresignPut(ctx, "u/u1/e1/blob/ab/abcd_1", 10*time.Minute)
	if err != nil {
		t.Fatalf("MinioStore.PresignPut offline failed: %v", err)
	}
	if !strings.HasPrefix(putURL, "https://rustfs.example.com/clipgear/u/u1/e1/blob/ab/abcd_1?") {
		t.Fatalf("unexpected public PresignPut URL: %s", putURL)
	}

	getURL, err := ms.PresignGet(ctx, "u/u1/e1/blob/ab/abcd_1", 15*time.Minute)
	if err != nil {
		t.Fatalf("MinioStore.PresignGet offline failed: %v", err)
	}
	if !strings.HasPrefix(getURL, "https://rustfs.example.com/clipgear/u/u1/e1/blob/ab/abcd_1?") {
		t.Fatalf("unexpected public PresignGet URL: %s", getURL)
	}
}

func TestMemoryObjectStore_PresignPutStatGetRemoveAndDelay(t *testing.T) {
	mem := s3store.NewMemoryObjectStore()
	defer mem.Close()

	ctx := context.Background()
	key := "u/user-1/e1/blob/aa/aabbccdd_uuid1"
	payload := bytes.Repeat([]byte("zero-knowledge-ciphertext-"), 128)

	// Initially missing -> ErrObjectNotFound.
	if _, err := mem.StatObject(ctx, key); !errors.Is(err, s3store.ErrObjectNotFound) {
		t.Fatalf("expected ErrObjectNotFound initially, got %v", err)
	}

	// PresignPut and upload via real HTTP PUT.
	putURL, err := mem.PresignPut(ctx, key, 10*time.Minute)
	if err != nil {
		t.Fatalf("PresignPut failed: %v", err)
	}

	// Calling GET on a PUT-presigned URL must be rejected.
	badMethodResp, err := http.Get(putURL)
	if err != nil {
		t.Fatalf("GET on putURL transport error: %v", err)
	}
	_ = badMethodResp.Body.Close()
	if badMethodResp.StatusCode != http.StatusForbidden && badMethodResp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("expected 403/405 for wrong method on presigned URL, got %d", badMethodResp.StatusCode)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPut, putURL, bytes.NewReader(payload))
	if err != nil {
		t.Fatalf("NewRequest PUT: %v", err)
	}
	putResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("HTTP PUT failed: %v", err)
	}
	_ = putResp.Body.Close()
	if putResp.StatusCode != http.StatusOK {
		t.Fatalf("expected PUT 200 OK, got %d", putResp.StatusCode)
	}
	if got := mem.PutRequests(); got != 1 {
		t.Fatalf("expected PutRequests() == 1, got %d", got)
	}

	// StatObject returns exact byte size.
	size, err := mem.StatObject(ctx, key)
	if err != nil {
		t.Fatalf("StatObject after PUT failed: %v", err)
	}
	if size != int64(len(payload)) {
		t.Fatalf("StatObject size = %d, want %d", size, len(payload))
	}

	// Inject artificial download delay and verify PresignGet returns exact bytes.
	mem.SetGetDelay(20 * time.Millisecond)
	getURL, err := mem.PresignGet(ctx, key, 15*time.Minute)
	if err != nil {
		t.Fatalf("PresignGet failed: %v", err)
	}

	start := time.Now()
	getResp, err := http.Get(getURL)
	if err != nil {
		t.Fatalf("HTTP GET failed: %v", err)
	}
	downloaded, err := io.ReadAll(getResp.Body)
	_ = getResp.Body.Close()
	if err != nil {
		t.Fatalf("read GET body: %v", err)
	}
	if getResp.StatusCode != http.StatusOK {
		t.Fatalf("expected GET 200 OK, got %d", getResp.StatusCode)
	}
	if !bytes.Equal(downloaded, payload) {
		t.Fatal("downloaded payload does not match uploaded payload")
	}
	if elapsed := time.Since(start); elapsed < 15*time.Millisecond {
		t.Fatalf("expected download delay to apply, elapsed=%v", elapsed)
	}
	if got := mem.GetRequests(); got != 1 {
		t.Fatalf("expected GetRequests() == 1, got %d", got)
	}
	mem.SetGetDelay(0)

	// RemoveObjects deletes the object and subsequent StatObject returns ErrObjectNotFound.
	if err := mem.RemoveObjects(ctx, []string{key, "non-existent-key"}); err != nil {
		t.Fatalf("RemoveObjects failed: %v", err)
	}
	if _, err := mem.StatObject(ctx, key); !errors.Is(err, s3store.ErrObjectNotFound) {
		t.Fatalf("expected ErrObjectNotFound after RemoveObjects, got %v", err)
	}
}

func TestMemoryObjectStore_ConcurrentAccessRaceSafe(t *testing.T) {
	mem := s3store.NewMemoryObjectStore()
	defer mem.Close()

	ctx := context.Background()
	const workers = 8
	done := make(chan error, workers)

	for i := 0; i < workers; i++ {
		i := i
		go func() {
			key := "u/concurrent/e1/blob/ab/item_" + string(rune('a'+i))
			data := bytes.Repeat([]byte{byte('A' + i)}, 256)

			putURL, err := mem.PresignPut(ctx, key, time.Minute)
			if err != nil {
				done <- err
				return
			}
			req, _ := http.NewRequestWithContext(ctx, http.MethodPut, putURL, bytes.NewReader(data))
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				done <- err
				return
			}
			_ = resp.Body.Close()

			if _, err := mem.StatObject(ctx, key); err != nil {
				done <- err
				return
			}
			getURL, err := mem.PresignGet(ctx, key, time.Minute)
			if err != nil {
				done <- err
				return
			}
			getResp, err := http.Get(getURL)
			if err != nil {
				done <- err
				return
			}
			got, _ := io.ReadAll(getResp.Body)
			_ = getResp.Body.Close()
			if !bytes.Equal(got, data) {
				done <- errors.New("concurrent payload mismatch")
				return
			}
			done <- mem.RemoveObject(ctx, key)
		}()
	}

	for i := 0; i < workers; i++ {
		if err := <-done; err != nil {
			t.Fatalf("concurrent worker error: %v", err)
		}
	}
}
