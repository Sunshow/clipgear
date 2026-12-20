package platform_test

import (
	"testing"

	"clipgear/internal/platform"
)

func TestValidateAndNormalizeServerURL(t *testing.T) {
	validCases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "bare private IPv4 with port defaults to http",
			in:   "192.168.9.6:8090",
			want: "http://192.168.9.6:8090",
		},
		{
			name: "bare private IPv4 without port defaults to http and trims slash",
			in:   "  192.168.9.6/ ",
			want: "http://192.168.9.6",
		},
		{
			name: "bare CGNAT/Tailscale IPv4 defaults to http",
			in:   "100.88.12.34:8090/",
			want: "http://100.88.12.34:8090",
		},
		{
			name: "bracketed IPv6 with port defaults to http",
			in:   "[fd00::1]:8090/",
			want: "http://[fd00::1]:8090",
		},
		{
			name: "unbracketed bare IPv6 wraps brackets and defaults to http",
			in:   "fd00::1",
			want: "http://[fd00::1]",
		},
		{
			name: "localhost and mDNS .local hostnames default to http",
			in:   "NAS.local:8090/",
			want: "http://nas.local:8090",
		},
		{
			name: "single-label LAN hostname defaults to http",
			in:   "fnos-nas:8090",
			want: "http://fnos-nas:8090",
		},
		{
			name: "public domain without scheme defaults to https",
			in:   "Clip.Evyla.net:8443/",
			want: "https://clip.evyla.net:8443",
		},
		{
			name: "public domain with subpath preserves subpath",
			in:   "sync.example.com/clipgear///",
			want: "https://sync.example.com/clipgear",
		},
		{
			name: "explicit https on LAN IP is preserved",
			in:   "HTTPS://192.168.9.6:8443/",
			want: "https://192.168.9.6:8443",
		},
		{
			name: "explicit http on domain is preserved",
			in:   "HTTP://clip.example.com:8090/",
			want: "http://clip.example.com:8090",
		},
	}

	for _, tc := range validCases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := platform.ValidateAndNormalizeServerURL(tc.in)
			if err != nil {
				t.Fatalf("ValidateAndNormalizeServerURL(%q) unexpected error: %v", tc.in, err)
			}
			if got != tc.want {
				t.Fatalf("ValidateAndNormalizeServerURL(%q) = %q, want %q", tc.in, got, tc.want)
			}
			if norm := platform.NormalizeServerURL(tc.in); norm != tc.want {
				t.Fatalf("NormalizeServerURL(%q) = %q, want %q", tc.in, norm, tc.want)
			}
		})
	}

	invalidCases := []struct {
		name string
		in   string
	}{
		{name: "empty", in: "   "},
		{name: "whitespace inside url", in: "http://192.168.1.1 :8090"},
		{name: "unsupported scheme", in: "ftp://192.168.1.1:21"},
		{name: "malformed single slash scheme", in: "http:/192.168.1.1:8090"},
		{name: "userinfo rejected", in: "http://alice:secret@192.168.1.1:8090"},
		{name: "port out of range", in: "http://192.168.1.1:70000"},
		{name: "port zero", in: "192.168.1.1:0"},
		{name: "non-numeric port without scheme", in: "192.168.1.1:abc"},
		{name: "empty host", in: "https:///path"},
	}

	for _, tc := range invalidCases {
		t.Run("invalid_"+tc.name, func(t *testing.T) {
			if got, err := platform.ValidateAndNormalizeServerURL(tc.in); err == nil {
				t.Fatalf("ValidateAndNormalizeServerURL(%q) expected error, got %q", tc.in, got)
			}
		})
	}
}
