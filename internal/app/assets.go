package app

import (
	"fmt"
	"net/http"
	"os"
	"runtime"
	"strings"

	"clipgear/internal/blob"
)

const defaultAppIconSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64" fill="none">
<rect width="64" height="64" rx="14" fill="#E5E7EB"/>
<rect x="16" y="14" width="32" height="36" rx="6" stroke="#6B7280" stroke-width="3.5"/>
<path d="M24 26H40M24 34H36" stroke="#6B7280" stroke-width="3.5" stroke-linecap="round"/>
</svg>`

func NewLocalAssetMiddleware(blobs blob.Manager, next http.Handler) http.Handler {
	return NewLocalAssetMiddlewareWithScreenshot(blobs, nil, next)
}

func NewLocalAssetMiddlewareWithScreenshot(blobs blob.Manager, screenshotMgr *ScreenshotManager, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/local-assets/") {
			if next != nil {
				next.ServeHTTP(w, r)
			} else {
				http.NotFound(w, r)
			}
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		rel := strings.TrimPrefix(r.URL.Path, "/local-assets/")
		parts := strings.SplitN(rel, "/", 2)
		if len(parts) != 2 || parts[1] == "" {
			http.Error(w, "bad asset path", http.StatusBadRequest)
			return
		}

		kind, key := parts[0], parts[1]
		switch kind {
		case "thumb":
			if !blob.IsValidSHA256Hex(key) {
				http.Error(w, "invalid thumb hash", http.StatusBadRequest)
				return
			}
			p := blobs.ThumbPath(key)
			if st, err := os.Stat(p); err != nil || st.IsDir() {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			w.Header().Set("Content-Type", "image/png")
			http.ServeFile(w, r, p)

		case "blob":
			if !blob.IsValidSHA256Hex(key) {
				http.Error(w, "invalid blob hash", http.StatusBadRequest)
				return
			}
			p := blobs.BlobPath(key)
			if st, err := os.Stat(p); err != nil || st.IsDir() {
				if ensureErr := blobs.EnsureBlob(r.Context(), key); ensureErr != nil {
					http.NotFound(w, r)
					return
				}
				if st2, statErr := os.Stat(p); statErr != nil || st2.IsDir() {
					http.NotFound(w, r)
					return
				}
			}
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			http.ServeFile(w, r, p)

		case "icon":
			if !blob.IsValidBundleID(key) {
				http.Error(w, "invalid bundle id", http.StatusBadRequest)
				return
			}
			p := blobs.IconPath(key)
			if st, err := os.Stat(p); err == nil && !st.IsDir() {
				w.Header().Set("Cache-Control", "public, max-age=86400")
				w.Header().Set("Content-Type", "image/png")
				http.ServeFile(w, r, p)
				return
			}
			w.Header().Set("Cache-Control", "public, max-age=300")
			w.Header().Set("Content-Type", "image/svg+xml; charset=utf-8")
			if r.Method != http.MethodHead {
				_, _ = w.Write([]byte(defaultAppIconSVG))
			}

		case "screenshot":
			if screenshotMgr == nil {
				http.NotFound(w, r)
				return
			}
			screenshotMgr.ServeAsset(w, r, key)

		case "env":
			if key != "platform.js" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
			if r.Method != http.MethodHead {
				_, _ = fmt.Fprintf(w, "window.__CLIPGEAR_PLATFORM__ = %q;\n", runtime.GOOS)
			}

		default:
			http.Error(w, "unknown asset category", http.StatusBadRequest)
		}
	})
}
