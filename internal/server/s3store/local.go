package s3store

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const LocalObjectRoutePrefix = "/api/v1/storage/objects/"

// LocalFSConfig 配置本地磁盘对象存储（免外部 S3 部署模式）。
type LocalFSConfig struct {
	RootDir        string
	SigningSecret  []byte
	PublicBaseURL  string // 可选公网基地址（为空时返回根相对路径 /api/v1/storage/objects/...）
	MaxUploadBytes int64
}

// LocalFSStore 基于服务端本地文件系统的 ObjectStore 实现，自带 HMAC 预签名校验的 HTTP 直传/直下 Handler。
type LocalFSStore struct {
	rootDir        string
	signingKey     []byte
	publicBaseURL  string
	maxUploadBytes int64
}

var _ ObjectStore = (*LocalFSStore)(nil)

// NewLocalFSStore 创建本地磁盘对象存储实例。
func NewLocalFSStore(cfg LocalFSConfig) (*LocalFSStore, error) {
	cleanRoot := strings.TrimSpace(cfg.RootDir)
	if cleanRoot == "" {
		return nil, errors.New("local storage root directory is required")
	}
	absRoot, err := filepath.Abs(cleanRoot)
	if err != nil {
		return nil, fmt.Errorf("resolve local storage root: %w", err)
	}
	if len(cfg.SigningSecret) < 16 {
		return nil, errors.New("local storage signing secret must be at least 16 bytes")
	}

	// 使用域分离派生独立签名子密钥，避免与 JWT 签名直接混用原始密钥
	mac := hmac.New(sha256.New, cfg.SigningSecret)
	mac.Write([]byte("clipgear:local-storage-presign:v1"))
	derivedKey := mac.Sum(nil)

	maxBytes := cfg.MaxUploadBytes
	if maxBytes <= 0 {
		maxBytes = 64 << 20 // 默认上限 64 MiB
	}

	return &LocalFSStore{
		rootDir:        absRoot,
		signingKey:     derivedKey,
		publicBaseURL:  strings.TrimRight(strings.TrimSpace(cfg.PublicBaseURL), "/"),
		maxUploadBytes: maxBytes,
	}, nil
}

// EnsureBucket 确保本地存储根目录存在且可写。
func (s *LocalFSStore) EnsureBucket(_ context.Context) error {
	return os.MkdirAll(s.rootDir, 0o750)
}

// ObjectHTTPHandler 返回挂载到 /api/v1/storage/objects/ 的预签名 PUT/GET HTTP 处理器。
func (s *LocalFSStore) ObjectHTTPHandler() http.Handler {
	return http.HandlerFunc(s.handleHTTP)
}

func (s *LocalFSStore) resolveSafePath(rawKey string) (cleanKey string, fullPath string, err error) {
	if rawKey == "" || strings.HasPrefix(rawKey, "/") || strings.ContainsAny(rawKey, "\\\x00") {
		return "", "", errors.New("invalid object key")
	}
	segs := strings.Split(rawKey, "/")
	for _, seg := range segs {
		if seg == "" || seg == "." || seg == ".." {
			return "", "", errors.New("invalid object key segment")
		}
	}
	cleanKey = strings.Join(segs, "/")
	candidate := filepath.Join(s.rootDir, filepath.FromSlash(cleanKey))
	rel, relErr := filepath.Rel(s.rootDir, candidate)
	if relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", "", errors.New("object key escapes storage root")
	}
	return cleanKey, candidate, nil
}

func (s *LocalFSStore) sign(method, cleanKey, expMs string) string {
	mac := hmac.New(sha256.New, s.signingKey)
	mac.Write([]byte(method))
	mac.Write([]byte("\n"))
	mac.Write([]byte(cleanKey))
	mac.Write([]byte("\n"))
	mac.Write([]byte(expMs))
	return hex.EncodeToString(mac.Sum(nil))
}

func (s *LocalFSStore) presign(method, rawKey string, expiry time.Duration) (string, error) {
	cleanKey, _, err := s.resolveSafePath(rawKey)
	if err != nil {
		return "", err
	}
	if expiry == 0 {
		expiry = 15 * time.Minute
	}
	expMs := strconv.FormatInt(time.Now().Add(expiry).UnixMilli(), 10)
	sig := s.sign(method, cleanKey, expMs)

	q := url.Values{}
	q.Set("expires", expMs)
	q.Set("sig", sig)

	relURL := LocalObjectRoutePrefix + escapeObjectKey(cleanKey) + "?" + q.Encode()
	if s.publicBaseURL != "" {
		return s.publicBaseURL + relURL, nil
	}
	return relURL, nil
}

// PresignPut 签发本地存储预签名上传 URL。
func (s *LocalFSStore) PresignPut(ctx context.Context, key string, expiry time.Duration) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return s.presign(http.MethodPut, key, expiry)
}

// PresignGet 签发本地存储预签名下载 URL。
func (s *LocalFSStore) PresignGet(ctx context.Context, key string, expiry time.Duration) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return s.presign(http.MethodGet, key, expiry)
}

// StatObject 查询本地磁盘对象大小，不存在时返回 ErrObjectNotFound。
func (s *LocalFSStore) StatObject(ctx context.Context, key string) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	_, target, err := s.resolveSafePath(key)
	if err != nil {
		return 0, err
	}
	st, statErr := os.Stat(target)
	if statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			return 0, ErrObjectNotFound
		}
		return 0, statErr
	}
	if st.IsDir() {
		return 0, ErrObjectNotFound
	}
	return st.Size(), nil
}

// RemoveObject 删除单个本地磁盘对象（不存在时幂等返回 nil）。
func (s *LocalFSStore) RemoveObject(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if strings.TrimSpace(key) == "" {
		return nil
	}
	_, target, err := s.resolveSafePath(key)
	if err != nil {
		return err
	}
	if rmErr := os.Remove(target); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
		return rmErr
	}
	return nil
}

// RemoveObjects 批量删除多个本地磁盘对象。
func (s *LocalFSStore) RemoveObjects(ctx context.Context, keys []string) error {
	var errs []error
	for _, k := range keys {
		if err := s.RemoveObject(ctx, k); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (s *LocalFSStore) handleHTTP(w http.ResponseWriter, r *http.Request) {
	rawPath := r.URL.EscapedPath()
	if !strings.HasPrefix(rawPath, LocalObjectRoutePrefix) {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPut && r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	segs := strings.Split(strings.TrimPrefix(rawPath, LocalObjectRoutePrefix), "/")
	for i, seg := range segs {
		unescaped, err := url.PathUnescape(seg)
		if err != nil {
			http.Error(w, "bad object key", http.StatusBadRequest)
			return
		}
		segs[i] = unescaped
	}
	cleanKey, targetPath, err := s.resolveSafePath(strings.Join(segs, "/"))
	if err != nil {
		http.Error(w, "invalid object key", http.StatusBadRequest)
		return
	}

	expStr := r.URL.Query().Get("expires")
	sigHex := r.URL.Query().Get("sig")
	expMs, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || time.Now().UnixMilli() > expMs {
		http.Error(w, "presigned url expired", http.StatusForbidden)
		return
	}
	expectedSig, _ := hex.DecodeString(s.sign(r.Method, cleanKey, expStr))
	gotSig, err := hex.DecodeString(sigHex)
	if err != nil || !hmac.Equal(gotSig, expectedSig) {
		http.Error(w, "invalid presigned signature", http.StatusForbidden)
		return
	}

	switch r.Method {
	case http.MethodPut:
		parentDir := filepath.Dir(targetPath)
		if err := os.MkdirAll(parentDir, 0o750); err != nil {
			http.Error(w, "mkdir failed", http.StatusInternalServerError)
			return
		}
		tmpFile, err := os.CreateTemp(parentDir, ".upload-*")
		if err != nil {
			http.Error(w, "create temp file failed", http.StatusInternalServerError)
			return
		}
		tmpPath := tmpFile.Name()
		cleanupTmp := func() {
			_ = tmpFile.Close()
			_ = os.Remove(tmpPath)
		}

		limitedBody := http.MaxBytesReader(w, r.Body, s.maxUploadBytes)
		if _, copyErr := io.Copy(tmpFile, limitedBody); copyErr != nil {
			cleanupTmp()
			var maxBytesErr *http.MaxBytesError
			if errors.As(copyErr, &maxBytesErr) {
				http.Error(w, "upload exceeds maximum allowed blob size", http.StatusRequestEntityTooLarge)
				return
			}
			http.Error(w, "read upload stream failed", http.StatusBadRequest)
			return
		}
		if err := tmpFile.Close(); err != nil {
			_ = os.Remove(tmpPath)
			http.Error(w, "flush upload failed", http.StatusInternalServerError)
			return
		}
		_ = os.Chmod(tmpPath, 0o640)
		if err := os.Rename(tmpPath, targetPath); err != nil {
			_ = os.Remove(tmpPath)
			http.Error(w, "commit upload failed", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusOK)

	case http.MethodGet:
		f, openErr := os.Open(targetPath)
		if openErr != nil {
			if errors.Is(openErr, os.ErrNotExist) {
				http.NotFound(w, r)
				return
			}
			http.Error(w, "open object failed", http.StatusInternalServerError)
			return
		}
		defer f.Close()
		st, statErr := f.Stat()
		if statErr != nil || st.IsDir() {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Cache-Control", "private, max-age=86400, immutable")
		http.ServeContent(w, r, "", st.ModTime(), f)
	}
}
