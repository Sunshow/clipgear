package sync

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"

	"clipgear/pkg/syncproto"
)

func TestAPIClient_PresignedErrorMessages(t *testing.T) {
	t.Run("local storage plain text 500 error omits s3 prefix and includes detail", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "mkdir failed", http.StatusInternalServerError)
		}))
		defer srv.Close()

		client := newAPIClient(srv.Client(), nil, nil)
		client.setSession(1, srv.URL, "u1", "d1", "tok", "", 0)

		err := client.PutPresigned(context.Background(), "/api/v1/storage/objects/u/u1/e1/blob/aa/test", []byte("cipher"))
		if err == nil {
			t.Fatal("expected PutPresigned to fail")
		}
		got := err.Error()
		if strings.Contains(strings.ToLower(got), "s3 ") {
			t.Fatalf("expected storage-agnostic error without 's3' prefix, got %q", got)
		}
		want := "blob presigned put failed with status 500: mkdir failed"
		if got != want {
			t.Fatalf("unexpected error: got %q, want %q", got, want)
		}
	})

	t.Run("s3 xml error extracts code and message cleanly", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?>
<Error>
  <Code>SignatureDoesNotMatch</Code>
  <Message>The request signature we calculated does not match the signature you provided.</Message>
</Error>`))
		}))
		defer srv.Close()

		client := newAPIClient(srv.Client(), nil, nil)
		err := client.PutPresigned(context.Background(), srv.URL+"/bucket/key", []byte("cipher"))
		if err == nil {
			t.Fatal("expected PutPresigned to fail")
		}
		want := "blob presigned put failed with status 403: SignatureDoesNotMatch: The request signature we calculated does not match the signature you provided."
		if err.Error() != want {
			t.Fatalf("unexpected xml error summary: got %q, want %q", err.Error(), want)
		}
	})

	t.Run("html gateway error page is ignored to keep UI message clean", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte("<!DOCTYPE html><html><head><title>502 Bad Gateway</title></head><body><h1>502 Bad Gateway</h1></body></html>"))
		}))
		defer srv.Close()

		client := newAPIClient(srv.Client(), nil, nil)
		_, err := client.GetPresigned(context.Background(), srv.URL+"/api/v1/storage/objects/k")
		if err == nil {
			t.Fatal("expected GetPresigned to fail")
		}
		want := "blob presigned get failed with status 502"
		if err.Error() != want {
			t.Fatalf("expected html body to be omitted, got %q, want %q", err.Error(), want)
		}
	})

	t.Run("presigned get 404 returns missing_blob APIError without s3 wording", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotFound)
		}))
		defer srv.Close()

		client := newAPIClient(srv.Client(), nil, nil)
		_, err := client.GetPresigned(context.Background(), srv.URL+"/api/v1/storage/objects/missing")
		if err == nil {
			t.Fatal("expected GetPresigned 404 to fail")
		}
		var apiErr *APIError
		if !errors.As(err, &apiErr) {
			t.Fatalf("expected *APIError, got %T (%v)", err, err)
		}
		if apiErr.Code != syncproto.ErrCodeMissingBlob {
			t.Fatalf("expected code %q, got %q", syncproto.ErrCodeMissingBlob, apiErr.Code)
		}
		if apiErr.Message != "blob object not found" {
			t.Fatalf("unexpected 404 message: got %q", apiErr.Message)
		}
	})

	t.Run("overlong plain text error body is truncated to single line", func(t *testing.T) {
		longBody := strings.Repeat("permission denied on host mount\n", 12)
		detail := summarizePresignedErrorBody([]byte(longBody))
		if strings.Contains(detail, "\n") {
			t.Fatalf("expected single-line detail, got %q", detail)
		}
		if !strings.HasSuffix(detail, "...") {
			t.Fatalf("expected truncated detail to end with '...', got %q", detail)
		}
		if len([]rune(detail)) != maxPresignedErrDetailRunes+3 {
			t.Fatalf("unexpected rune length %d", len([]rune(detail)))
		}
	})
}

func TestSyncHTTPProxy_BypassesPrivateLANAndCGNAT(t *testing.T) {
	if runtime.GOOS != "windows" {
		// Windows 环境变量名不区分大小写，设置小写空值会直接覆盖掉大写 HTTP_PROXY / HTTPS_PROXY。
		t.Setenv("http_proxy", "")
		t.Setenv("https_proxy", "")
		t.Setenv("no_proxy", "")
	}
	t.Setenv("NO_PROXY", "")
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:18888")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:18888")

	bypassURLs := []string{
		"http://192.168.9.6:8090/api/v1/auth/login",
		"http://10.0.0.12:8090/api/v1/sync/changes",
		"http://172.20.1.5:8090/api/v1/vault",
		"http://100.88.1.2:8090/api/v1/auth/refresh",
		"http://127.0.0.1:8090/healthz",
		"http://[fd00::1]:8090/api/v1/auth/login",
		"http://[::1]:8090/api/v1/auth/login",
		"http://localhost:8090/api/v1/auth/login",
		"http://nas.local:8090/api/v1/auth/login",
	}
	for _, rawURL := range bypassURLs {
		req, err := http.NewRequest(http.MethodGet, rawURL, nil)
		if err != nil {
			t.Fatalf("NewRequest(%q): %v", rawURL, err)
		}
		proxyURL, err := syncHTTPProxy(req)
		if err != nil {
			t.Fatalf("syncHTTPProxy(%q) error = %v", rawURL, err)
		}
		if proxyURL != nil {
			t.Fatalf("expected direct connection (nil proxy) for LAN/private target %q, got %v", rawURL, proxyURL)
		}
	}

	pubReq, err := http.NewRequest(http.MethodGet, "https://clip.evyla.net:8443/api/v1/auth/login", nil)
	if err != nil {
		t.Fatalf("NewRequest(public): %v", err)
	}
	pubProxy, err := syncHTTPProxy(pubReq)
	if err != nil {
		t.Fatalf("syncHTTPProxy(public) error = %v", err)
	}
	if pubProxy == nil || pubProxy.Host != "127.0.0.1:18888" {
		t.Fatalf("expected public domain to honor HTTPS_PROXY 127.0.0.1:18888, got %v", pubProxy)
	}
}

func TestAPIClient_GatewayHTMLSanitizationAndTransportHints(t *testing.T) {
	t.Run("openresty 400 plain HTTP sent to HTTPS port returns clear Chinese guidance without HTML", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`<html>
<head><title>400 The plain HTTP request was sent to HTTPS port</title></head>
<body>
<center><h1>400 Bad Request</h1></center>
<center>The plain HTTP request was sent to HTTPS port</center>
<hr><center>openresty</center>
</body>
</html>`))
		}))
		defer srv.Close()

		client := newAPIClient(srv.Client(), nil, nil)
		_, err := client.Login(context.Background(), srv.URL, syncproto.LoginRequest{
			Username: "alice",
			Password: "pw",
		})
		if err == nil {
			t.Fatal("expected 400 error")
		}
		got := err.Error()
		if strings.Contains(strings.ToLower(got), "<html") {
			t.Fatalf("expected raw HTML tags stripped, got %q", got)
		}
		if !strings.Contains(got, "https://") || !strings.Contains(got, "HTTP 端口") {
			t.Fatalf("expected actionable HTTPS/HTTP port hint, got %q", got)
		}
	})

	t.Run("generic reverse proxy 502 HTML page extracts clean title only", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`<!DOCTYPE html><html><head><title>502 Bad Gateway</title></head><body><h1>502 Bad Gateway</h1><hr>nginx</body></html>`))
		}))
		defer srv.Close()

		client := newAPIClient(srv.Client(), nil, nil)
		_, err := client.Login(context.Background(), srv.URL, syncproto.LoginRequest{
			Username: "alice",
			Password: "pw",
		})
		if err == nil {
			t.Fatal("expected 502 error")
		}
		if err.Error() != "sync api 502: 502 Bad Gateway" {
			t.Fatalf("unexpected 502 summary: got %q", err.Error())
		}
	})

	t.Run("transport TLS and HTTP-on-HTTPS mismatch errors wrap friendly hints while preserving cause", func(t *testing.T) {
		cases := []struct {
			rawErr   error
			wantSub  string
		}{
			{
				rawErr:  errors.New("Post \"https://192.168.9.6:8090/api/v1/auth/login\": http: server gave HTTP response to HTTPS client"),
				wantSub: "改为 http://",
			},
			{
				rawErr:  errors.New("tls: failed to verify certificate: x509: cannot validate certificate for 192.168.9.6 because it doesn't contain any IP SANs"),
				wantSub: "HTTPS 证书未包含当前 IP",
			},
			{
				rawErr:  errors.New("tls: failed to verify certificate: x509: certificate signed by unknown authority"),
				wantSub: "自签名 HTTPS 证书",
			},
		}
		for _, tc := range cases {
			wrapped := humanizeSyncTransportError(tc.rawErr)
			if !strings.Contains(wrapped.Error(), tc.wantSub) {
				t.Fatalf("humanizeSyncTransportError(%v) = %q, missing %q", tc.rawErr, wrapped.Error(), tc.wantSub)
			}
			if !errors.Is(wrapped, tc.rawErr) {
				t.Fatalf("expected original error cause preserved via %%w unwrap")
			}
		}
	})
}
