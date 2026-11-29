package blob

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	ErrInvalidHash     = errors.New("invalid sha256 hex")
	ErrInvalidBundleID = errors.New("invalid bundle id")

	sha256HexRe = regexp.MustCompile(`^[0-9a-f]{64}$`)
	bundleIDRe  = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)
)

func IsValidSHA256Hex(h string) bool {
	return sha256HexRe.MatchString(h)
}

func IsValidBundleID(id string) bool {
	return id != "" && id != "." && id != ".." && !strings.Contains(id, "..") && bundleIDRe.MatchString(id)
}

type ImageMeta struct {
	BlobHash    string
	ContentHash string
	Width       int
	Height      int
	ByteSize    int64
}

type Manager interface {
	PutBytes(data []byte) (sha256Hex string, byteSize int64, err error)
	GetBytes(sha256Hex string) ([]byte, error)
	BlobPath(sha256Hex string) string
	SaveNormalizedImage(rawBytes []byte) (*ImageMeta, error)
	GenerateThumbnail(blobHash string, maxHeightPx int) (thumbPath string, err error)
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
}

var _ Manager = (*FSManager)(nil)

func NewFSManager(blobsDir, thumbsDir, iconsDir string) (*FSManager, error) {
	for _, d := range []string{blobsDir, thumbsDir, iconsDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, fmt.Errorf("mkdir %s: %w", d, err)
		}
	}
	return &FSManager{
		blobsDir:  blobsDir,
		thumbsDir: thumbsDir,
		iconsDir:  iconsDir,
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

func (m *FSManager) PutBytes(data []byte) (string, int64, error) {
	sum := sha256.Sum256(data)
	hash := hex.EncodeToString(sum[:])
	return m.putWithHash(hash, data)
}

func writeFileAtomic(target string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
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
	if err := os.Rename(tmpName, target); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

func (m *FSManager) putWithHash(hash string, data []byte) (string, int64, error) {
	target := m.BlobPath(hash)
	if target == "" {
		return "", 0, ErrInvalidHash
	}
	if st, err := os.Stat(target); err == nil && !st.IsDir() && st.Size() == int64(len(data)) {
		return hash, st.Size(), nil
	}
	if err := writeFileAtomic(target, data, 0o644); err != nil {
		return "", 0, fmt.Errorf("write blob: %w", err)
	}
	return hash, int64(len(data)), nil
}

func (m *FSManager) GetBytes(sha256Hex string) ([]byte, error) {
	target := m.BlobPath(sha256Hex)
	if target == "" {
		return nil, ErrInvalidHash
	}
	return os.ReadFile(target)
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
	if err := writeFileAtomic(p, pngBytes, 0o644); err != nil {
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
	thumbsBytes, err := sumDirBytes(m.thumbsDir)
	if err != nil {
		return 0, 0, err
	}
	return blobsBytes, thumbsBytes, nil
}

func (m *FSManager) DeleteUnreferenced(referenced map[string]struct{}) (int, error) {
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
