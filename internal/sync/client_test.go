package sync

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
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
