package model

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
)

func NewID() (string, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return "", err
	}
	return id.String(), nil
}

func NewDeviceID() string {
	return uuid.NewString()
}

func NormalizeFilePaths(paths []string) []string {
	seen := make(map[string]struct{}, len(paths))
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			continue
		}
		cleaned := filepath.Clean(trimmed)
		if _, ok := seen[cleaned]; ok {
			continue
		}
		seen[cleaned] = struct{}{}
		out = append(out, cleaned)
	}
	sort.Strings(out)
	return out
}

func HashFiles(paths []string) string {
	norm := NormalizeFilePaths(paths)
	h := sha256.New()
	h.Write([]byte("file:"))
	h.Write([]byte(strings.Join(norm, "\n")))
	return hex.EncodeToString(h.Sum(nil))
}

func HashImage(normalizedPNG []byte) string {
	h := sha256.New()
	h.Write([]byte("image:"))
	h.Write(normalizedPNG)
	return hex.EncodeToString(h.Sum(nil))
}

func HashText(plainText string) string {
	h := sha256.New()
	h.Write([]byte("text:"))
	h.Write([]byte(plainText))
	return hex.EncodeToString(h.Sum(nil))
}

func MakeSnippet(s string, maxRunes int) (snippet string, truncated bool) {
	if maxRunes <= 0 {
		return "", len(s) > 0
	}
	if utf8.RuneCountInString(s) <= maxRunes {
		return s, false
	}
	count := 0
	for idx := range s {
		if count == maxRunes {
			return s[:idx], true
		}
		count++
	}
	return s, false
}
