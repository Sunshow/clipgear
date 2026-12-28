package blob

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"clipgear/pkg/model"
)

var (
	ErrInvalidHash      = errors.New("invalid sha256 hex")
	ErrInvalidBundleID  = errors.New("invalid bundle id")
	ErrBlobHashMismatch = errors.New("blob sha256 mismatch")

	sha256HexRe = regexp.MustCompile(`^[0-9a-f]{64}$`)
	bundleIDRe  = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)
)

func IsValidSHA256Hex(h string) bool {
	return sha256HexRe.MatchString(h)
}

func IsValidBundleID(id string) bool {
	return id != "" && id != "." && id != ".." && !strings.Contains(id, "..") && bundleIDRe.MatchString(id)
}

func IsTransientWindowsFileLockErrForOS(goos string, err error) bool {
	if goos != "windows" || err == nil {
		return false
	}
	if errors.Is(err, os.ErrPermission) {
		return true
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		// Win32 ERROR_ACCESS_DENIED (5), ERROR_SHARING_VIOLATION (32), ERROR_LOCK_VIOLATION (33)
		return errno == 5 || errno == 32 || errno == 33
	}
	return false
}

func isTransientWindowsFileLockErr(err error) bool {
	return IsTransientWindowsFileLockErrForOS(runtime.GOOS, err)
}

type ImageMeta struct {
	BlobHash    string
	ContentHash string
	Width       int
	Height      int
	ByteSize    int64
}

type RemoteBlobProvider interface {
	FetchBlob(ctx context.Context, plainSHA256 string) ([]byte, error)
}

type RemoteBlobProviderFunc func(ctx context.Context, plainSHA256 string) ([]byte, error)

func (f RemoteBlobProviderFunc) FetchBlob(ctx context.Context, plainSHA256 string) ([]byte, error) {
	return f(ctx, plainSHA256)
}

type Manager interface {
	PutBytes(data []byte) (sha256Hex string, byteSize int64, err error)
	GetBytes(sha256Hex string) ([]byte, error)
	GetBytesContext(ctx context.Context, sha256Hex string) ([]byte, error)
	EnsureBlob(ctx context.Context, sha256Hex string) error
	HasLocalBlob(sha256Hex string) bool
	SetRemoteProvider(p RemoteBlobProvider)
	BlobPath(sha256Hex string) string
	StagedFilePath(itemID, fileName string) string
	StageFileBytes(itemID, fileName string, data []byte, modTimeMs int64) (stagedPath string, err error)
	StageFileFromBlob(ctx context.Context, itemID, fileName, sha256Hex string, modTimeMs int64) (stagedPath string, err error)
	StageFileFromLocalPath(itemID, fileName, srcPath string, consumeSource bool, modTimeMs int64) (stagedPath string, err error)
	PruneStagedFiles(referencedItemIDs map[string]struct{}) (deletedCount int, err error)
	SaveNormalizedImage(rawBytes []byte) (*ImageMeta, error)
	GenerateThumbnail(blobHash string, maxHeightPx int) (thumbPath string, err error)
	PutThumbBytes(imageBlobHash string, pngBytes []byte) error
	ThumbPath(blobHash string) string
	HasAppIcon(bundleID string) bool
	SaveAppIcon(bundleID string, pngBytes []byte) (iconPath string, err error)
	IconPath(bundleID string) string
	DirSizes() (blobsBytes int64, thumbsBytes int64, err error)
	DeleteUnreferenced(referencedHashes map[string]struct{}) (deletedCount int, err error)
}

type FSManager struct {
	blobsDir  string
	thumbsDir string
	iconsDir  string
	stagedDir string

	writeMu  sync.Mutex
	remoteMu sync.RWMutex
	remote   RemoteBlobProvider
}

var _ Manager = (*FSManager)(nil)

func NewFSManager(blobsDir, thumbsDir, iconsDir string) (*FSManager, error) {
	stagedDir := filepath.Join(filepath.Dir(blobsDir), "staged_files")
	for _, d := range []string{blobsDir, thumbsDir, iconsDir, stagedDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, fmt.Errorf("mkdir %s: %w", d, err)
		}
	}
	return &FSManager{
		blobsDir:  blobsDir,
		thumbsDir: thumbsDir,
		iconsDir:  iconsDir,
		stagedDir: stagedDir,
	}, nil
}

func (m *FSManager) BlobPath(sha256Hex string) string {
	if !IsValidSHA256Hex(sha256Hex) {
		return ""
	}
	return filepath.Join(m.blobsDir, sha256Hex[:2], sha256Hex)
}

func (m *FSManager) ThumbPath(blobHash string) string {
	if !IsValidSHA256Hex(blobHash) {
		return ""
	}
	return filepath.Join(m.thumbsDir, blobHash[:2], blobHash+"_thumb.png")
}

func (m *FSManager) IconPath(bundleID string) string {
	if !IsValidBundleID(bundleID) {
		return ""
	}
	return filepath.Join(m.iconsDir, bundleID+".png")
}

func (m *FSManager) HasLocalBlob(sha256Hex string) bool {
	p := m.BlobPath(sha256Hex)
	if p == "" {
		return false
	}
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func (m *FSManager) StagedFilePath(itemID, fileName string) string {
	if !IsValidBundleID(itemID) {
		return ""
	}
	safeName := model.SanitizeFileName(fileName)
	target := filepath.Join(m.stagedDir, itemID, safeName)
	rel, err := filepath.Rel(m.stagedDir, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return ""
	}
	return target
}

func (m *FSManager) StageFileBytes(itemID, fileName string, data []byte, modTimeMs int64) (string, error) {
	target := m.StagedFilePath(itemID, fileName)
	if target == "" {
		return "", ErrInvalidBundleID
	}
	if st, err := os.Stat(target); err == nil && !st.IsDir() && st.Size() == int64(len(data)) {
		return target, nil
	}
	if err := m.writeFileAtomic(target, data, 0o644, true); err != nil {
		return "", err
	}
	if modTimeMs > 0 {
		mt := time.UnixMilli(modTimeMs)
		_ = os.Chtimes(target, mt, mt)
	}
	return target, nil
}

func (m *FSManager) StageFileFromBlob(ctx context.Context, itemID, fileName, sha256Hex string, modTimeMs int64) (string, error) {
	target := m.StagedFilePath(itemID, fileName)
	if target == "" {
		return "", ErrInvalidBundleID
	}
	if err := m.EnsureBlob(ctx, sha256Hex); err != nil {
		return "", err
	}
	srcPath := m.BlobPath(sha256Hex)
	srcInfo, err := os.Stat(srcPath)
	if err != nil {
		return "", err
	}
	if st, statErr := os.Stat(target); statErr == nil && !st.IsDir() && st.Size() == srcInfo.Size() {
		return target, nil
	}

	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	srcFile, err := os.Open(srcPath)
	if err != nil {
		return "", err
	}
	tmpFile, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		_ = srcFile.Close()
		return "", err
	}
	tmpName := tmpFile.Name()
	_, copyErr := io.Copy(tmpFile, srcFile)
	_ = srcFile.Close()
	closeErr := tmpFile.Close()
	if copyErr != nil {
		_ = os.Remove(tmpName)
		return "", copyErr
	}
	if closeErr != nil {
		_ = os.Remove(tmpName)
		return "", closeErr
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		_ = os.Remove(tmpName)
		return "", err
	}
	if modTimeMs > 0 {
		mt := time.UnixMilli(modTimeMs)
		_ = os.Chtimes(tmpName, mt, mt)
	}

	m.writeMu.Lock()
	defer m.writeMu.Unlock()

	if st, statErr := os.Stat(target); statErr == nil && !st.IsDir() && st.Size() == srcInfo.Size() {
		_ = os.Remove(tmpName)
		return target, nil
	}

	var lastErr error
	attempts := 1
	if runtime.GOOS == "windows" {
		attempts = 8
	}
	for i := 0; i < attempts; i++ {
		if rnErr := os.Rename(tmpName, target); rnErr == nil {
			return target, nil
		} else {
			lastErr = rnErr
		}
		if st, statErr := os.Stat(target); statErr == nil && !st.IsDir() && st.Size() == srcInfo.Size() {
			_ = os.Remove(tmpName)
			return target, nil
		}
		if i+1 < attempts && isTransientWindowsFileLockErr(lastErr) {
			time.Sleep(time.Duration(i+1) * 10 * time.Millisecond)
		} else {
			break
		}
	}
	_ = os.Remove(tmpName)
	return "", lastErr
}

func (m *FSManager) StageFileFromLocalPath(itemID, fileName, srcPath string, consumeSource bool, modTimeMs int64) (string, error) {
	target := m.StagedFilePath(itemID, fileName)
	if target == "" {
		return "", ErrInvalidBundleID
	}
	srcInfo, err := os.Stat(srcPath)
	if err != nil {
		return "", err
	}
	if srcInfo.IsDir() {
		return "", errors.New("cannot stage directory as regular file")
	}
	if !consumeSource {
		if st, statErr := os.Stat(target); statErr == nil && !st.IsDir() && st.Size() == srcInfo.Size() {
			return target, nil
		}
	}

	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}

	if consumeSource {
		m.writeMu.Lock()
		renameErr := os.Rename(srcPath, target)
		m.writeMu.Unlock()
		if renameErr == nil {
			_ = os.Chmod(target, 0o644)
			if modTimeMs > 0 {
				mt := time.UnixMilli(modTimeMs)
				_ = os.Chtimes(target, mt, mt)
			}
			return target, nil
		}
	}

	srcFile, err := os.Open(srcPath)
	if err != nil {
		return "", err
	}
	tmpFile, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		_ = srcFile.Close()
		return "", err
	}
	tmpName := tmpFile.Name()
	_, copyErr := io.Copy(tmpFile, srcFile)
	_ = srcFile.Close()
	closeErr := tmpFile.Close()
	if copyErr != nil {
		_ = os.Remove(tmpName)
		return "", copyErr
	}
	if closeErr != nil {
		_ = os.Remove(tmpName)
		return "", closeErr
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		_ = os.Remove(tmpName)
		return "", err
	}
	if modTimeMs > 0 {
		mt := time.UnixMilli(modTimeMs)
		_ = os.Chtimes(tmpName, mt, mt)
	}

	m.writeMu.Lock()
	defer m.writeMu.Unlock()

	var lastErr error
	attempts := 1
	if runtime.GOOS == "windows" {
		attempts = 8
	}
	for i := 0; i < attempts; i++ {
		if rnErr := os.Rename(tmpName, target); rnErr == nil {
			if consumeSource {
				_ = os.Remove(srcPath)
			}
			return target, nil
		} else {
			lastErr = rnErr
		}
		if i+1 < attempts && isTransientWindowsFileLockErr(lastErr) {
			time.Sleep(time.Duration(i+1) * 10 * time.Millisecond)
		} else {
			break
		}
	}
	_ = os.Remove(tmpName)
	return "", lastErr
}

func (m *FSManager) PruneStagedFiles(referencedItemIDs map[string]struct{}) (int, error) {
	entries, err := os.ReadDir(m.stagedDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	deleted := 0
	for _, entry := range entries {
		name := entry.Name()
		if _, ok := referencedItemIDs[name]; ok && entry.IsDir() {
			continue
		}
		if rmErr := os.RemoveAll(filepath.Join(m.stagedDir, name)); rmErr == nil {
			deleted++
		}
	}
	return deleted, nil
}

func (m *FSManager) PutBytes(data []byte) (string, int64, error) {
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	return m.putWithHash(hash, data)
}

func (m *FSManager) writeFileAtomic(target string, data []byte, perm os.FileMode, immutable bool) error {
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if immutable {
		if st, err := os.Stat(target); err == nil && !st.IsDir() && st.Size() == int64(len(data)) {
			return nil
		}
	}

	f, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := f.Name()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Chmod(tmpName, perm); err != nil {
		_ = os.Remove(tmpName)
		return err
	}

	m.writeMu.Lock()
	defer m.writeMu.Unlock()

	if immutable {
		// Re-check under lock: on Windows NTFS, overwriting a file that another goroutine
		// is concurrently reading returns ERROR_ACCESS_DENIED; content-addressed files are identical.
		if st, err := os.Stat(target); err == nil && !st.IsDir() && st.Size() == int64(len(data)) {
			_ = os.Remove(tmpName)
			return nil
		}
	}

	var lastErr error
	attempts := 1
	if runtime.GOOS == "windows" {
		attempts = 8
	}
	for i := 0; i < attempts; i++ {
		if err := os.Rename(tmpName, target); err == nil {
			return nil
		} else {
			lastErr = err
		}
		if immutable {
			if st, statErr := os.Stat(target); statErr == nil && !st.IsDir() && st.Size() == int64(len(data)) {
				_ = os.Remove(tmpName)
				return nil
			}
		}
		if i+1 < attempts && isTransientWindowsFileLockErr(lastErr) {
			time.Sleep(time.Duration(i+1) * 10 * time.Millisecond)
		} else {
			break
		}
	}
	_ = os.Remove(tmpName)
	return lastErr
}

func (m *FSManager) putWithHash(hash string, data []byte) (string, int64, error) {
	target := m.BlobPath(hash)
	if target == "" {
		return "", 0, ErrInvalidHash
	}
	if st, err := os.Stat(target); err == nil && !st.IsDir() && st.Size() == int64(len(data)) {
		return hash, st.Size(), nil
	}
	if err := m.writeFileAtomic(target, data, 0o644, true); err != nil {
		return "", 0, fmt.Errorf("write blob: %w", err)
	}
	return hash, int64(len(data)), nil
}

func (m *FSManager) SetRemoteProvider(p RemoteBlobProvider) {
	m.remoteMu.Lock()
	defer m.remoteMu.Unlock()
	m.remote = p
}

func (m *FSManager) PutThumbBytes(imageBlobHash string, pngBytes []byte) error {
	p := m.ThumbPath(imageBlobHash)
	if p == "" {
		return ErrInvalidHash
	}
	if len(pngBytes) == 0 {
		return errors.New("empty thumb bytes")
	}
	return m.writeFileAtomic(p, pngBytes, 0o644, false)
}

func (m *FSManager) EnsureBlob(ctx context.Context, sha256Hex string) error {
	target := m.BlobPath(sha256Hex)
	if target == "" {
		return ErrInvalidHash
	}
	st, statErr := os.Stat(target)
	if statErr == nil && !st.IsDir() {
		return nil
	}

	m.remoteMu.RLock()
	remote := m.remote
	m.remoteMu.RUnlock()
	if remote == nil {
		if statErr != nil {
			return statErr
		}
		return os.ErrNotExist
	}

	if ctx == nil {
		ctx = context.Background()
	}
	data, err := remote.FetchBlob(ctx, sha256Hex)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(data)
	actualHex := hex.EncodeToString(sum[:])
	if actualHex != sha256Hex {
		return fmt.Errorf("%w: expected %s, got %s", ErrBlobHashMismatch, sha256Hex, actualHex)
	}
	_, _, err = m.putWithHash(sha256Hex, data)
	return err
}

func readFileWithRetry(target string) ([]byte, error) {
	attempts := 1
	if runtime.GOOS == "windows" {
		attempts = 8
	}
	var lastErr error
	for i := 0; i < attempts; i++ {
		data, err := os.ReadFile(target)
		if err == nil {
			return data, nil
		}
		lastErr = err
		if i+1 < attempts && isTransientWindowsFileLockErr(err) {
			time.Sleep(time.Duration(i+1) * 10 * time.Millisecond)
			continue
		}
		return nil, err
	}
	return nil, lastErr
}

func (m *FSManager) GetBytes(sha256Hex string) ([]byte, error) {
	target := m.BlobPath(sha256Hex)
	if target == "" {
		return nil, ErrInvalidHash
	}
	return readFileWithRetry(target)
}

func (m *FSManager) GetBytesContext(ctx context.Context, sha256Hex string) ([]byte, error) {
	if err := m.EnsureBlob(ctx, sha256Hex); err != nil {
		return nil, err
	}
	return m.GetBytes(sha256Hex)
}

func (m *FSManager) HasAppIcon(bundleID string) bool {
	p := m.IconPath(bundleID)
	if p == "" {
		return false
	}
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func (m *FSManager) SaveAppIcon(bundleID string, pngBytes []byte) (string, error) {
	p := m.IconPath(bundleID)
	if p == "" {
		return "", ErrInvalidBundleID
	}
	if len(pngBytes) == 0 {
		return "", errors.New("empty icon bytes")
	}
	if err := m.writeFileAtomic(p, pngBytes, 0o644, false); err != nil {
		return "", err
	}
	return p, nil
}

func sumDirBytes(dir string) (int64, error) {
	var total int64
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		if d.IsDir() || strings.HasPrefix(d.Name(), ".tmp-") {
			return nil
		}
		info, statErr := d.Info()
		if statErr == nil {
			total += info.Size()
		}
		return nil
	})
	return total, err
}

func (m *FSManager) DirSizes() (int64, int64, error) {
	blobsBytes, err := sumDirBytes(m.blobsDir)
	if err != nil {
		return 0, 0, err
	}
	stagedBytes, err := sumDirBytes(m.stagedDir)
	if err != nil {
		return 0, 0, err
	}
	thumbsBytes, err := sumDirBytes(m.thumbsDir)
	if err != nil {
		return 0, 0, err
	}
	return blobsBytes + stagedBytes, thumbsBytes, nil
}

func (m *FSManager) DeleteUnreferenced(referenced map[string]struct{}) (int, error) {
	if len(referenced) == 0 {
		_, _ = m.PruneStagedFiles(map[string]struct{}{})
	}
	deleted := 0
	err := filepath.WalkDir(m.blobsDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		if d.IsDir() {
			return nil
		}
		name := d.Name()
		if !IsValidSHA256Hex(name) {
			return nil
		}
		if _, ok := referenced[name]; ok {
			return nil
		}
		if rmErr := os.Remove(path); rmErr == nil {
			deleted++
		}
		_ = os.Remove(m.ThumbPath(name))
		return nil
	})
	if err != nil {
		return deleted, err
	}

	// 同时清理缺少原图或无引用的孤儿缩略图
	_ = filepath.WalkDir(m.thumbsDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		name := d.Name()
		if !strings.HasSuffix(name, "_thumb.png") {
			return nil
		}
		hash := strings.TrimSuffix(name, "_thumb.png")
		if !IsValidSHA256Hex(hash) {
			return nil
		}
		if _, ok := referenced[hash]; !ok {
			_ = os.Remove(path)
		}
		return nil
	})
	return deleted, nil
}
