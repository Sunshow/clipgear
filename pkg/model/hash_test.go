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

func TestVirtualPlaceholderAndSafeFileHelpers(t *testing.T) {
	// 1. 网易 UU 远程 .uuremote_* 虚拟占位文件识别（跨平台路径与大小写）
	placeholders := []string{
		"/private/var/folders/xx/T/.uuremote_aeawu877252028485871",
		".uuremote_aeawu877252028485871",
		`C:\Users\demo\AppData\Local\Temp\.UURemote_998877`,
	}
	for _, p := range placeholders {
		if !model.IsVirtualPlaceholderFilePath(p) {
			t.Fatalf("expected %q to be recognized as virtual placeholder", p)
		}
	}
	realFiles := []string{
		"/Users/demo/report.pdf",
		"/Users/demo/.gitignore",
		"/Users/demo/.env.local",
		`D:\Projects\uuremote_notes.txt`,
	}
	for _, p := range realFiles {
		if model.IsVirtualPlaceholderFilePath(p) {
			t.Fatalf("expected %q NOT to be treated as virtual placeholder", p)
		}
	}

	// 2. 文件名安全清洗与重名去重（大小写不敏感）
	if got := model.SanitizeFileName("../../etc/passwd"); got != "passwd" {
		t.Fatalf("SanitizeFileName traversal = %q, want passwd", got)
	}
	if got := model.SanitizeFileName("CON.txt"); got != "_CON.txt" {
		t.Fatalf("SanitizeFileName Windows reserved = %q, want _CON.txt", got)
	}
	names := model.UniqueSafeFileNames([]string{"Report.pdf", "report.pdf", "report.pdf"})
	wantNames := []string{"Report.pdf", "report (2).pdf", "report (3).pdf"}
	if !reflect.DeepEqual(names, wantNames) {
		t.Fatalf("UniqueSafeFileNames = %v, want %v", names, wantNames)
	}

	// 3. 同步文件格式 UTI、PreviewMeta 解析与内容哈希顺序无关性
	uti := model.FormatSyncedFileUTI(2)
	if !model.IsSyncedFileFormatUTI(uti) {
		t.Fatalf("IsSyncedFileFormatUTI(%q) = false, want true", uti)
	}
	rawMeta := `{"count":2,"fileSync":true,"totalBytes":5,"syncedFiles":[{"name":"a.txt","byteSize":5,"sha256":"1111","uti":"com.sunshow.clipgear.file-data:0"},{"name":"b.txt","byteSize":0,"sha256":"2222","uti":"com.sunshow.clipgear.file-data:1"}]}`
	if !model.HasSyncedFilesMeta(rawMeta) {
		t.Fatal("expected HasSyncedFilesMeta=true")
	}
	parsed, totalBytes, ok := model.ParseSyncedFilesMeta(rawMeta)
	if !ok || totalBytes != 5 || len(parsed) != 2 || parsed[0].Name != "a.txt" || parsed[1].Name != "b.txt" {
		t.Fatalf("ParseSyncedFilesMeta unexpected: ok=%v total=%d parsed=%+v", ok, totalBytes, parsed)
	}
	if model.HasSyncedFilesMeta(`{"count":1,"firstName":"local.zip"}`) {
		t.Fatal("expected HasSyncedFilesMeta=false for local-only file meta")
	}

	ha := model.HashSyncedFiles([]model.SyncedFileMeta{
		{Name: "b.txt", ByteSize: 10, SHA256: "bbbb"},
		{Name: "a.txt", ByteSize: 5, SHA256: "aaaa"},
	})
	hb := model.HashSyncedFiles([]model.SyncedFileMeta{
		{Name: "a.txt", ByteSize: 5, SHA256: "aaaa"},
		{Name: "b.txt", ByteSize: 10, SHA256: "bbbb"},
	})
	if ha != hb || ha == model.HashFiles([]string{"/tmp/a.txt", "/tmp/b.txt"}) {
		t.Fatalf("expected deterministic isolated synced-file hash, got %q vs %q", ha, hb)
	}
}
