package model_test

import (
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"clipgear/pkg/model"
)

func TestNewID_TimeOrdered(t *testing.T) {
	id1, err := model.NewID()
	if err != nil {
		t.Fatalf("NewID() error = %v", err)
	}
	time.Sleep(2 * time.Millisecond)
	id2, err := model.NewID()
	if err != nil {
		t.Fatalf("NewID() error = %v", err)
	}
	if !(id1 < id2) {
		t.Fatalf("expected UUIDv7 lexical order id1 < id2, got %q >= %q", id1, id2)
	}
}

func TestNewDeviceID(t *testing.T) {
	d1 := model.NewDeviceID()
	d2 := model.NewDeviceID()
	if len(d1) != 36 || len(d2) != 36 {
		t.Fatalf("expected 36-char UUID strings, got %q and %q", d1, d2)
	}
	if d1 == d2 {
		t.Fatalf("expected distinct device IDs, got identical %q", d1)
	}
}

func TestNormalizeFilePaths(t *testing.T) {
	got := model.NormalizeFilePaths([]string{
		"  /Users/a/b/../c.txt  ",
		"",
		"   ",
		"/Users/a/a.txt",
		"/Users/a/c.txt",
	})
	want := []string{filepath.Clean("/Users/a/a.txt"), filepath.Clean("/Users/a/c.txt")}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("NormalizeFilePaths() = %v, want %v", got, want)
	}
}

func TestCanonicalHashes(t *testing.T) {
	// 文件哈希对输入顺序不敏感且去重
	h1 := model.HashFiles([]string{"/Users/a/b.txt", "/Users/a/a.txt", "/Users/a/b.txt"})
	h2 := model.HashFiles([]string{"/Users/a/a.txt", "/Users/a/b.txt"})
	if h1 != h2 || len(h1) != 64 {
		t.Fatalf("expected identical 64-hex file hash, got %q vs %q", h1, h2)
	}

	// 文本族统一按原样文本计算且与同字节图片哈希隔离命名空间
	ht := model.HashText("same-bytes")
	hi := model.HashImage([]byte("same-bytes"))
	if ht == hi {
		t.Fatalf("expected text hash and image hash namespaces to differ")
	}
}

func TestMakeSnippet(t *testing.T) {
	short, truncated := model.MakeSnippet("你好世界", 10)
	if truncated || short != "你好世界" {
		t.Fatalf("unexpected short snippet: %q, truncated=%v", short, truncated)
	}
	longText := "一二三四五六七八九十甲乙丙丁"
	got, truncated := model.MakeSnippet(longText, 10)
	if !truncated || got != "一二三四五六七八九十" {
		t.Fatalf("expected 10-rune snippet, got %q (truncated=%v)", got, truncated)
	}

	// 边界情况：maxRunes == 字符数、maxRunes <= 0、多字节 Emoji
	exact, truncated := model.MakeSnippet("一二三", 3)
	if truncated || exact != "一二三" {
		t.Fatalf("expected exact boundary not truncated, got %q (truncated=%v)", exact, truncated)
	}
	zero, truncated := model.MakeSnippet("abc", 0)
	if !truncated || zero != "" {
		t.Fatalf("expected empty truncated snippet for maxRunes=0, got %q (truncated=%v)", zero, truncated)
	}
	emptyZero, truncated := model.MakeSnippet("", 0)
	if truncated || emptyZero != "" {
		t.Fatalf("expected empty non-truncated snippet for empty input, got %q (truncated=%v)", emptyZero, truncated)
	}
	emoji, truncated := model.MakeSnippet("🚀🎉🔥✨", 2)
	if !truncated || emoji != "🚀🎉" {
		t.Fatalf("expected 2-emoji snippet, got %q (truncated=%v)", emoji, truncated)
	}
}
