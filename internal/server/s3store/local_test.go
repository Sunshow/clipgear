package s3store_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"clipgear/internal/server/s3store"
)

func TestLocalFSStore_PresignPutGetStatRemoveAndSecurity(t *testing.T) {
	ctx := context.Background()
	rootDir := filepath.Join(t.TempDir(), "blobs")
	secret := []byte("0123456789abcdef0123456789abcdef-signing-secret")

	store, err := s3store.NewLocalFSStore(s3store.LocalFSConfig{
		RootDir:        rootDir,
		SigningSecret:  secret,
		PublicBaseURL:  "", // 测试默认根相对路径模式
		MaxUploadBytes: 1024,
	})
	if err != nil {
		t.Fatalf("NewLocalFSStore: %v", err)
	}
	if err := store.EnsureBucket(ctx); err != nil {
		t.Fatalf("EnsureBucket: %v", err)
	}

	mux := http.NewServeMux()
	mux.Handle("PUT /api/v1/storage/objects/", store.ObjectHTTPHandler())
	mux.Handle("GET /api/v1/storage/objects/", store.ObjectHTTPHandler())
	srv := httptest.NewServer(mux)
	defer srv.Close()

	key := "u/user-1/e1/blob/ab/abcd1234_u1"
	putRelURL, err := store.PresignPut(ctx, key, 5*time.Minute)
	if err != nil {
		t.Fatalf("PresignPut: %v", err)
	}
	if !strings.HasPrefix(putRelURL, "/api/v1/storage/objects/") {
		t.Fatalf("expected root-relative URL when PublicBaseURL is empty, got %q", putRelURL)
	}

	// 1. 篡改方法：用 PUT 预签名 URL 发 GET 必须 403
	badMethodResp, err := http.Get(srv.URL + putRelURL)
	if err != nil {
		t.Fatalf("GET with PUT url failed: %v", err)
	}
	badMethodResp.Body.Close()
	if badMethodResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 when using PUT signature for GET, got %d", badMethodResp.StatusCode)
	}

	// 2. 超出 MaxUploadBytes (1024B) 必须 413 拒绝且不残留文件
	oversized := bytes.Repeat([]byte("x"), 2048)
	overReq, _ := http.NewRequest(http.MethodPut, srv.URL+putRelURL, bytes.NewReader(oversized))
	overResp, err := http.DefaultClient.Do(overReq)
	if err != nil {
		t.Fatalf("oversized PUT error: %v", err)
	}
	overResp.Body.Close()
	if overResp.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for oversized upload, got %d", overResp.StatusCode)
	}
	if _, err := store.StatObject(ctx, key); !errors.Is(err, s3store.ErrObjectNotFound) {
		t.Fatalf("expected no file persisted after 413, got err=%v", err)
	}

	// 3. 合法上传 -> StatObject -> PresignGet 下载验证
	payload := []byte("encrypted-ciphertext-payload-bytes")
	putReq, _ := http.NewRequest(http.MethodPut, srv.URL+putRelURL, bytes.NewReader(payload))
	putResp, err := http.DefaultClient.Do(putReq)
	if err != nil {
		t.Fatalf("valid PUT error: %v", err)
	}
	putResp.Body.Close()
	if putResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK on PUT, got %d", putResp.StatusCode)
	}

	sz, err := store.StatObject(ctx, key)
	if err != nil || sz != int64(len(payload)) {
		t.Fatalf("StatObject expected size=%d, got size=%d err=%v", len(payload), sz, err)
	}

	getRelURL, err := store.PresignGet(ctx, key, 5*time.Minute)
	if err != nil {
		t.Fatalf("PresignGet: %v", err)
	}
	getResp, err := http.Get(srv.URL + getRelURL)
	if err != nil {
		t.Fatalf("valid GET error: %v", err)
	}
	gotBytes, _ := io.ReadAll(getResp.Body)
	getResp.Body.Close()
	if getResp.StatusCode != http.StatusOK || !bytes.Equal(gotBytes, payload) {
		t.Fatalf("GET mismatch: status=%d got=%q", getResp.StatusCode, gotBytes)
	}

	// 4. 过期 URL 拒绝访问
	expiredRelURL, err := store.PresignGet(ctx, key, -1*time.Second)
	if err != nil {
		t.Fatalf("PresignGet expired: %v", err)
	}
	expResp, err := http.Get(srv.URL + expiredRelURL)
	if err != nil {
		t.Fatalf("expired GET error: %v", err)
	}
	expResp.Body.Close()
	if expResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for expired URL, got %d", expResp.StatusCode)
	}

	// 5. 路径穿越防护
	for _, badKey := range []string{"../escape", "u/../../etc/passwd", "/abs/path", `a\b`} {
		if _, err := store.PresignPut(ctx, badKey, time.Minute); err == nil {
			t.Fatalf("expected traversal key %q to be rejected", badKey)
		}
		if _, err := store.StatObject(ctx, badKey); err == nil {
			t.Fatalf("expected StatObject traversal key %q to be rejected", badKey)
		}
	}

	// 6. RemoveObjects 清理后返回 ErrObjectNotFound
	if err := store.RemoveObjects(ctx, []string{key}); err != nil {
		t.Fatalf("RemoveObjects: %v", err)
	}
	if _, err := store.StatObject(ctx, key); !errors.Is(err, s3store.ErrObjectNotFound) {
		t.Fatalf("expected ErrObjectNotFound after remove, got %v", err)
	}
}
