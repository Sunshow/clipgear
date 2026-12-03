package blob_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"

	"golang.org/x/image/tiff"

	"clipgear/internal/blob"
	"clipgear/pkg/model"
)

var _ blob.Manager = (*blob.FSManager)(nil)

func makeSampleImage(w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 20, G: 120, B: 220, A: 255})
		}
	}
	return img
}

func TestBlobManager_TIFFNormalizeThumbnailAndOrphanGC(t *testing.T) {
	root := t.TempDir()
	mgr, err := blob.NewFSManager(
		filepath.Join(root, "blobs"),
		filepath.Join(root, "thumbs"),
		filepath.Join(root, "icons"),
	)
	if err != nil {
		t.Fatalf("NewFSManager() error = %v", err)
	}

	// 1. 构造 600x400 TIFF 输入（模拟 macOS 截图）
	srcImg := makeSampleImage(600, 400)
	var tiffBuf bytes.Buffer
	if err := tiff.Encode(&tiffBuf, srcImg, nil); err != nil {
		t.Fatalf("tiff.Encode() error = %v", err)
	}

	meta, err := mgr.SaveNormalizedImage(tiffBuf.Bytes())
	if err != nil {
		t.Fatalf("SaveNormalizedImage() error = %v", err)
	}
	if meta.Width != 600 || meta.Height != 400 || len(meta.BlobHash) != 64 {
		t.Fatalf("unexpected image meta: %+v", meta)
	}

	// 验证落盘内容已转为合法 PNG
	savedBytes, err := mgr.GetBytes(meta.BlobHash)
	if err != nil {
		t.Fatalf("GetBytes() error = %v", err)
	}
	if _, err := png.Decode(bytes.NewReader(savedBytes)); err != nil {
		t.Fatalf("expected stored blob to be valid PNG, err=%v", err)
	}

	// 2. 生成高度上限 240px 的缩略图
	thumbPath, err := mgr.GenerateThumbnail(meta.BlobHash, 240)
	if err != nil {
		t.Fatalf("GenerateThumbnail() error = %v", err)
	}
	thumbFile, err := os.Open(thumbPath)
	if err != nil {
		t.Fatalf("open thumb: %v", err)
	}
	cfg, err := png.DecodeConfig(thumbFile)
	_ = thumbFile.Close()
	if err != nil || cfg.Height != 240 || cfg.Width != 360 {
		t.Fatalf("expected 360x240 thumbnail, got %dx%d (err=%v)", cfg.Width, cfg.Height, err)
	}

	// 3. 写入第二个未引用的孤儿 blob，测试 DeleteUnreferenced 仅清理孤儿原图与缩略图
	orphanHash, _, err := mgr.PutBytes([]byte("orphan-rich-html-payload"))
	if err != nil {
		t.Fatalf("PutBytes() error = %v", err)
	}

	deleted, err := mgr.DeleteUnreferenced(map[string]struct{}{
		meta.BlobHash: {},
	})
	if err != nil {
		t.Fatalf("DeleteUnreferenced() error = %v", err)
	}
	if deleted != 1 {
		t.Fatalf("expected 1 orphan deleted, got %d", deleted)
	}
	if _, err := os.Stat(mgr.BlobPath(orphanHash)); !os.IsNotExist(err) {
		t.Fatalf("expected orphan blob removed")
	}
	if _, err := os.Stat(mgr.ThumbPath(meta.BlobHash)); err != nil {
		t.Fatalf("expected referenced thumbnail retained, err=%v", err)
	}

	// 4. 验证应用图标保存与目录体积统计
	if _, err := mgr.SaveAppIcon("com.google.antigravity", savedBytes); err != nil || !mgr.HasAppIcon("com.google.antigravity") {
		t.Fatalf("SaveAppIcon / HasAppIcon failed: err=%v", err)
	}
	bSize, tSize, err := mgr.DirSizes()
	if err != nil || bSize <= 0 || tSize <= 0 {
		t.Fatalf("expected positive DirSizes, got blobs=%d thumbs=%d err=%v", bSize, tSize, err)
	}
}

func TestValidateIdentifiers(t *testing.T) {
	if blob.IsValidSHA256Hex("../../etc/passwd") {
		t.Fatal("expected traversal string rejected")
	}
	if blob.IsValidSHA256Hex(strings.Repeat("A", 64)) {
		t.Fatal("expected uppercase hex rejected")
	}
	if blob.IsValidSHA256Hex(strings.Repeat("a", 63)) {
		t.Fatal("expected short hex rejected")
	}
	if !blob.IsValidSHA256Hex(strings.Repeat("a", 64)) {
		t.Fatal("expected valid 64-char lowercase hex accepted")
	}
	if !blob.IsValidBundleID("com.google.antigravity-2") || blob.IsValidBundleID("../bad") {
		t.Fatal("bundleID validation failed")
	}
	for _, bad := range []string{"", ".", "..", "com..bad", "com/bad", "com\\bad", "com bad"} {
		if blob.IsValidBundleID(bad) {
			t.Fatalf("expected bundleID %q rejected", bad)
		}
	}
}

func TestBlobManager_PNGPassThroughSmallThumbAndEdgeCases(t *testing.T) {
	root := t.TempDir()
	mgr, err := blob.NewFSManager(
		filepath.Join(root, "blobs"),
		filepath.Join(root, "thumbs"),
		filepath.Join(root, "icons"),
	)
	if err != nil {
		t.Fatalf("NewFSManager() error = %v", err)
	}

	// PNG 输入应保持原始字节并计算一致的 ContentHash
	smallImg := makeSampleImage(120, 80)
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, smallImg); err != nil {
		t.Fatalf("png.Encode() error = %v", err)
	}
	rawPNG := pngBuf.Bytes()

	meta, err := mgr.SaveNormalizedImage(rawPNG)
	if err != nil {
		t.Fatalf("SaveNormalizedImage(PNG) error = %v", err)
	}
	if meta.ContentHash != model.HashImage(rawPNG) || meta.ByteSize != int64(len(rawPNG)) {
		t.Fatalf("expected PNG pass-through hash/size match, got %+v", meta)
	}

	// 小图（<= 默认 240px）缩略图不应放大，且重复生成命中缓存路径
	thumbPath, err := mgr.GenerateThumbnail(meta.BlobHash, 0)
	if err != nil {
		t.Fatalf("GenerateThumbnail(maxHeight=0) error = %v", err)
	}
	f, err := os.Open(thumbPath)
	if err != nil {
		t.Fatalf("open small thumb: %v", err)
	}
	cfg, err := png.DecodeConfig(f)
	_ = f.Close()
	if err != nil || cfg.Width != 120 || cfg.Height != 80 {
		t.Fatalf("expected 120x80 unscaled thumb, got %dx%d (err=%v)", cfg.Width, cfg.Height, err)
	}
	thumbPath2, err := mgr.GenerateThumbnail(meta.BlobHash, 240)
	if err != nil || thumbPath2 != thumbPath {
		t.Fatalf("expected cached thumb path %q, got %q (err=%v)", thumbPath, thumbPath2, err)
	}

	// 损坏图片应返回错误
	if _, err := mgr.SaveNormalizedImage([]byte("not-an-image")); err == nil {
		t.Fatal("expected error decoding invalid image bytes")
	}

	// 非法哈希与非法 BundleID 边界检查
	if mgr.BlobPath("bad") != "" || mgr.ThumbPath("bad") != "" || mgr.IconPath("../bad") != "" {
		t.Fatal("expected empty paths for invalid identifiers")
	}
	if _, err := mgr.GetBytes("bad"); !errors.Is(err, blob.ErrInvalidHash) {
		t.Fatalf("expected ErrInvalidHash from GetBytes, got %v", err)
	}
	if _, err := mgr.GenerateThumbnail("bad", 240); !errors.Is(err, blob.ErrInvalidHash) {
		t.Fatalf("expected ErrInvalidHash from GenerateThumbnail, got %v", err)
	}
	if mgr.HasAppIcon("../bad") {
		t.Fatal("expected HasAppIcon false for invalid bundle id")
	}
	if _, err := mgr.SaveAppIcon("../bad", rawPNG); !errors.Is(err, blob.ErrInvalidBundleID) {
		t.Fatalf("expected ErrInvalidBundleID from SaveAppIcon, got %v", err)
	}
	if _, err := mgr.SaveAppIcon("com.example.empty", nil); err == nil {
		t.Fatal("expected error saving empty icon bytes")
	}

	// 孤儿缩略图（即使缺少对应原图 blob）也应被 DeleteUnreferenced 回收
	danglingHash := strings.Repeat("b", 64)
	danglingThumb := mgr.ThumbPath(danglingHash)
	if err := os.MkdirAll(filepath.Dir(danglingThumb), 0o755); err != nil {
		t.Fatalf("MkdirAll() error = %v", err)
	}
	if err := os.WriteFile(danglingThumb, rawPNG, 0o644); err != nil {
		t.Fatalf("WriteFile() error = %v", err)
	}
	if _, err := mgr.DeleteUnreferenced(map[string]struct{}{meta.BlobHash: {}}); err != nil {
		t.Fatalf("DeleteUnreferenced() error = %v", err)
	}
	if _, err := os.Stat(danglingThumb); !os.IsNotExist(err) {
		t.Fatalf("expected dangling orphan thumbnail removed, stat err=%v", err)
	}
}

func TestBlobManager_ConcurrentPutAndThumbnail(t *testing.T) {
	root := t.TempDir()
	mgr, err := blob.NewFSManager(
		filepath.Join(root, "blobs"),
		filepath.Join(root, "thumbs"),
		filepath.Join(root, "icons"),
	)
	if err != nil {
		t.Fatalf("NewFSManager() error = %v", err)
	}

	img := makeSampleImage(300, 300)
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatalf("png.Encode() error = %v", err)
	}
	rawPNG := pngBuf.Bytes()

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			meta, err := mgr.SaveNormalizedImage(rawPNG)
			if err != nil {
				t.Errorf("worker %d SaveNormalizedImage error: %v", worker, err)
				return
			}
			if _, err := mgr.GenerateThumbnail(meta.BlobHash, 120); err != nil {
				t.Errorf("worker %d GenerateThumbnail error: %v", worker, err)
			}
			if _, _, err := mgr.PutBytes([]byte("shared-payload")); err != nil {
				t.Errorf("worker %d PutBytes error: %v", worker, err)
			}
			if _, err := mgr.SaveAppIcon("com.sunshow.clipgear", rawPNG); err != nil {
				t.Errorf("worker %d SaveAppIcon error: %v", worker, err)
			}
			_, _, _ = mgr.DirSizes()
		}(i)
	}
	wg.Wait()
}

func TestBlobManager_PutThumbBytesAndEnsureBlobRemoteProvider(t *testing.T) {
	root := t.TempDir()
	mgr, err := blob.NewFSManager(
		filepath.Join(root, "blobs"),
		filepath.Join(root, "thumbs"),
		filepath.Join(root, "icons"),
	)
	if err != nil {
		t.Fatalf("NewFSManager() error = %v", err)
	}

	// 1. PutThumbBytes 原子写入 ThumbPath(imageHash) 且可读，非法输入返回错误
	img := makeSampleImage(80, 60)
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		t.Fatalf("png.Encode() error = %v", err)
	}
	thumbPNG := pngBuf.Bytes()
	imageHash := strings.Repeat("c", 64)

	if err := mgr.PutThumbBytes("invalid-hash", thumbPNG); !errors.Is(err, blob.ErrInvalidHash) {
		t.Fatalf("expected ErrInvalidHash from PutThumbBytes, got %v", err)
	}
	if err := mgr.PutThumbBytes(imageHash, nil); err == nil {
		t.Fatal("expected error from PutThumbBytes with empty bytes")
	}
	if err := mgr.PutThumbBytes(imageHash, thumbPNG); err != nil {
		t.Fatalf("PutThumbBytes() error = %v", err)
	}
	gotThumb, err := os.ReadFile(mgr.ThumbPath(imageHash))
	if err != nil || !bytes.Equal(gotThumb, thumbPNG) {
		t.Fatalf("expected written thumb readable and identical, err=%v", err)
	}

	// 2. 未注册 RemoteBlobProvider 时缺失对象返回不存在错误
	ctx := context.Background()
	remotePayload := []byte("remote-encrypted-then-decrypted-large-blob-payload")
	sum := sha256.Sum256(remotePayload)
	validHash := hex.EncodeToString(sum[:])

	if _, err := mgr.GetBytesContext(ctx, validHash); !os.IsNotExist(err) {
		t.Fatalf("expected os.IsNotExist without remote provider, got %v", err)
	}

	// 3. 注册 Mock RemoteBlobProvider：校验不匹配拒绝落盘，匹配落盘且二次调用走本地磁盘
	tamperedHash := strings.Repeat("d", 64)
	missingHash := strings.Repeat("e", 64)
	var fetchCalls atomic.Int32

	mgr.SetRemoteProvider(blob.RemoteBlobProviderFunc(func(_ context.Context, plainSHA256 string) ([]byte, error) {
		fetchCalls.Add(1)
		switch plainSHA256 {
		case validHash:
			return remotePayload, nil
		case tamperedHash:
			return []byte("corrupted-payload-wrong-sha256"), nil
		default:
			return nil, errors.New("remote blob not found")
		}
	}))

	// 远端返回数据 SHA-256 不匹配：拒绝落盘并返回错误
	if _, err := mgr.GetBytesContext(ctx, tamperedHash); err == nil {
		t.Fatal("expected error when remote payload sha256 mismatches")
	}
	if _, err := os.Stat(mgr.BlobPath(tamperedHash)); !os.IsNotExist(err) {
		t.Fatalf("expected mismatched blob not written to disk, stat err=%v", err)
	}

	// 远端返回错误：透传错误且不落盘
	if err := mgr.EnsureBlob(ctx, missingHash); err == nil {
		t.Fatal("expected error when remote fetch fails")
	}
	if _, err := os.Stat(mgr.BlobPath(missingHash)); !os.IsNotExist(err) {
		t.Fatalf("expected failed remote blob not written to disk, stat err=%v", err)
	}

	// 重置计数，验证合法哈希首次触发远端拉取并落盘，第二次直接走本地磁盘
	fetchCalls.Store(0)
	got1, err := mgr.GetBytesContext(ctx, validHash)
	if err != nil || !bytes.Equal(got1, remotePayload) {
		t.Fatalf("first GetBytesContext() failed: err=%v", err)
	}
	if got := fetchCalls.Load(); got != 1 {
		t.Fatalf("expected 1 remote fetch call on cold miss, got %d", got)
	}
	if _, err := os.Stat(mgr.BlobPath(validHash)); err != nil {
		t.Fatalf("expected fetched blob persisted on disk, stat err=%v", err)
	}

	got2, err := mgr.GetBytesContext(ctx, validHash)
	if err != nil || !bytes.Equal(got2, remotePayload) {
		t.Fatalf("second GetBytesContext() failed: err=%v", err)
	}
	if err := mgr.EnsureBlob(ctx, validHash); err != nil {
		t.Fatalf("EnsureBlob() on cached blob error = %v", err)
	}
	if got := fetchCalls.Load(); got != 1 {
		t.Fatalf("expected second read to hit local disk with remote calls kept at 1, got %d", got)
	}
}

func TestIsTransientWindowsFileLockErrForOS(t *testing.T) {
	sharingViolation := &os.PathError{Op: "open", Path: "blob", Err: syscall.Errno(32)}
	lockViolation := &os.PathError{Op: "open", Path: "blob", Err: syscall.Errno(33)}
	accessDenied := &os.PathError{Op: "rename", Path: "blob", Err: syscall.Errno(5)}

	for _, err := range []error{sharingViolation, lockViolation, accessDenied, os.ErrPermission} {
		if !blob.IsTransientWindowsFileLockErrForOS("windows", err) {
			t.Fatalf("expected %v to be recognized as transient on windows", err)
		}
		if blob.IsTransientWindowsFileLockErrForOS("darwin", err) {
			t.Fatalf("expected %v not to be treated as windows lock err on darwin", err)
		}
	}
	if blob.IsTransientWindowsFileLockErrForOS("windows", os.ErrNotExist) {
		t.Fatal("expected os.ErrNotExist not to be retried")
	}
	if blob.IsTransientWindowsFileLockErrForOS("windows", nil) {
		t.Fatal("expected nil error not to be retried")
	}
}
