package s3store

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

var (
	ErrObjectNotFound  = errors.New("s3 object not found")
	ErrInvalidEndpoint = errors.New("invalid s3 endpoint")
)

// ObjectStore 抽象服务端对 S3 兼容对象存储的操作（支持双端点预签名与内存模拟实现）。
type ObjectStore interface {
	EnsureBucket(ctx context.Context) error
	PresignPut(ctx context.Context, key string, expiry time.Duration) (string, error)
	PresignGet(ctx context.Context, key string, expiry time.Duration) (string, error)
	StatObject(ctx context.Context, key string) (int64, error)
	RemoveObject(ctx context.Context, key string) error
	RemoveObjects(ctx context.Context, keys []string) error
}

// ParseS3Endpoint 解析并归一化 S3 端点配置：
// 兼容裸 "host:port"（使用 fallbackSSL）与带协议头的 "http://host:port/" 或 "https://domain/"，
// 自动剥离协议前缀与尾部斜杠，防止 minio.New 因包含协议头或路径报 invalid endpoint 错误。
func ParseS3Endpoint(raw string, fallbackSSL bool) (hostPort string, useSSL bool, err error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false, fmt.Errorf("%w: empty endpoint", ErrInvalidEndpoint)
	}

	if strings.Contains(s, "://") {
		u, parseErr := url.Parse(s)
		if parseErr != nil {
			return "", false, fmt.Errorf("%w: %v", ErrInvalidEndpoint, parseErr)
		}
		switch strings.ToLower(u.Scheme) {
		case "http":
			useSSL = false
		case "https":
			useSSL = true
		default:
			return "", false, fmt.Errorf("%w: unsupported scheme %q", ErrInvalidEndpoint, u.Scheme)
		}
		if u.Host == "" || u.RawQuery != "" || u.Fragment != "" {
			return "", false, fmt.Errorf("%w: invalid url %q", ErrInvalidEndpoint, raw)
		}
		if strings.TrimRight(u.Path, "/") != "" {
			return "", false, fmt.Errorf("%w: endpoint must not contain subpath %q", ErrInvalidEndpoint, u.Path)
		}
		return u.Host, useSSL, nil
	}

	s = strings.TrimRight(s, "/")
	if s == "" || strings.ContainsAny(s, "/?# \t\r\n") {
		return "", false, fmt.Errorf("%w: %q", ErrInvalidEndpoint, raw)
	}
	u, parseErr := url.Parse("http://" + s)
	if parseErr != nil || u.Host != s || u.Host == "" {
		return "", false, fmt.Errorf("%w: %q", ErrInvalidEndpoint, raw)
	}
	return s, fallbackSSL, nil
}

// MinioConfig 配置基于 minio-go/v7 的双端点 S3 存储客户端。
type MinioConfig struct {
	Endpoint       string
	PublicEndpoint string
	Region         string
	Bucket         string
	AccessKey      string
	SecretKey      string
	UseSSL         bool
	PathStyle      bool
}

// MinioStore 使用内网客户端执行 Stat/Remove/MakeBucket，使用公网客户端离线签发 Presigned PUT/GET URL。
type MinioStore struct {
	bucket         string
	region         string
	isR2           bool
	internalClient *minio.Client
	publicClient   *minio.Client
}

var _ ObjectStore = (*MinioStore)(nil)

// NewMinioStore 初始化双端点 S3 存储实例。
func NewMinioStore(cfg MinioConfig) (*MinioStore, error) {
	bucket := strings.TrimSpace(cfg.Bucket)
	if bucket == "" {
		return nil, errors.New("s3 bucket is required")
	}
	if strings.TrimSpace(cfg.AccessKey) == "" || cfg.SecretKey == "" {
		return nil, errors.New("s3 access key and secret key are required")
	}

	internalHost, internalSSL, err := ParseS3Endpoint(cfg.Endpoint, cfg.UseSSL)
	if err != nil {
		return nil, fmt.Errorf("parse S3_ENDPOINT: %w", err)
	}
	isR2 := strings.HasSuffix(strings.ToLower(strings.Split(internalHost, ":")[0]), ".r2.cloudflarestorage.com")

	region := strings.TrimSpace(cfg.Region)
	if region == "" {
		if isR2 {
			region = "auto"
		} else {
			region = "us-east-1"
		}
	}

	publicRaw := strings.TrimSpace(cfg.PublicEndpoint)
	if publicRaw == "" {
		publicRaw = cfg.Endpoint
	}
	publicHost, publicSSL, err := ParseS3Endpoint(publicRaw, cfg.UseSSL)
	if err != nil {
		return nil, fmt.Errorf("parse S3_PUBLIC_ENDPOINT: %w", err)
	}

	lookup := minio.BucketLookupDNS
	if cfg.PathStyle {
		lookup = minio.BucketLookupPath
	}
	creds := credentials.NewStaticV4(strings.TrimSpace(cfg.AccessKey), cfg.SecretKey, "")

	internalClient, err := minio.New(internalHost, &minio.Options{
		Creds:        creds,
		Secure:       internalSSL,
		Region:       region,
		BucketLookup: lookup,
	})
	if err != nil {
		return nil, fmt.Errorf("init internal s3 client: %w", err)
	}

	publicClient := internalClient
	if publicHost != internalHost || publicSSL != internalSSL {
		publicClient, err = minio.New(publicHost, &minio.Options{
			Creds:        creds,
			Secure:       publicSSL,
			Region:       region,
			BucketLookup: lookup,
		})
		if err != nil {
			return nil, fmt.Errorf("init public s3 presign client: %w", err)
		}
	}

	return &MinioStore{
		bucket:         bucket,
		region:         region,
		isR2:           isR2,
		internalClient: internalClient,
		publicClient:   publicClient,
	}, nil
}

// EnsureBucket 检查目标 Bucket 是否存在，不存在则尝试自动创建。
// 针对 Cloudflare R2 Free Tier 最小权限（单桶 Object Read & Write）API Token，若桶级 HEAD/MakeBucket 返回 AccessDenied，
// 自动降级通过无副作用的对象级 StatObject 探活，避免强制要求账号级 Admin 令牌。
func (s *MinioStore) EnsureBucket(ctx context.Context) error {
	exists, err := s.internalClient.BucketExists(ctx, s.bucket)
	if err != nil {
		errResp := minio.ToErrorResponse(err)
		if s.isR2 && (errResp.StatusCode == http.StatusForbidden || errResp.Code == "AccessDenied") {
			if _, statErr := s.StatObject(ctx, ".clipgear-r2-probe"); errors.Is(statErr, ErrObjectNotFound) || statErr == nil {
				return nil
			}
		}
		return fmt.Errorf("check s3 bucket %q: %w", s.bucket, err)
	}
	if exists {
		return nil
	}
	if err := s.internalClient.MakeBucket(ctx, s.bucket, minio.MakeBucketOptions{Region: s.region}); err != nil {
		errResp := minio.ToErrorResponse(err)
		if errResp.Code == "BucketAlreadyOwnedByYou" || errResp.Code == "BucketAlreadyExists" {
			return nil
		}
		if s.isR2 && (errResp.StatusCode == http.StatusForbidden || errResp.Code == "AccessDenied") {
			if _, statErr := s.StatObject(ctx, ".clipgear-r2-probe"); errors.Is(statErr, ErrObjectNotFound) || statErr == nil {
				return nil
			}
		}
		return fmt.Errorf("create s3 bucket %q: %w", s.bucket, err)
	}
	return nil
}

// PresignPut 使用公网端点客户端离线生成加密对象的 Presigned PUT URL。
func (s *MinioStore) PresignPut(ctx context.Context, key string, expiry time.Duration) (string, error) {
	if key == "" {
		return "", errors.New("s3 object key is empty")
	}
	u, err := s.publicClient.PresignedPutObject(ctx, s.bucket, key, expiry)
	if err != nil {
		return "", fmt.Errorf("presign put %q: %w", key, err)
	}
	return u.String(), nil
}

// PresignGet 使用公网端点客户端离线生成加密对象的 Presigned GET URL。
func (s *MinioStore) PresignGet(ctx context.Context, key string, expiry time.Duration) (string, error) {
	if key == "" {
		return "", errors.New("s3 object key is empty")
	}
	u, err := s.publicClient.PresignedGetObject(ctx, s.bucket, key, expiry, nil)
	if err != nil {
		return "", fmt.Errorf("presign get %q: %w", key, err)
	}
	return u.String(), nil
}

// StatObject 查询内网 S3 对象大小，不存在时统一返回 ErrObjectNotFound。
func (s *MinioStore) StatObject(ctx context.Context, key string) (int64, error) {
	if key == "" {
		return 0, ErrObjectNotFound
	}
	info, err := s.internalClient.StatObject(ctx, s.bucket, key, minio.StatObjectOptions{})
	if err != nil {
		errResp := minio.ToErrorResponse(err)
		if errResp.StatusCode == http.StatusNotFound || errResp.Code == "NoSuchKey" || errResp.Code == "NoSuchObject" {
			return 0, ErrObjectNotFound
		}
		return 0, fmt.Errorf("stat s3 object %q: %w", key, err)
	}
	return info.Size, nil
}

// RemoveObject 删除单个 S3 对象（不存在时幂等成功）。
func (s *MinioStore) RemoveObject(ctx context.Context, key string) error {
	if key == "" {
		return nil
	}
	if err := s.internalClient.RemoveObject(ctx, s.bucket, key, minio.RemoveObjectOptions{}); err != nil {
		errResp := minio.ToErrorResponse(err)
		if errResp.StatusCode == http.StatusNotFound || errResp.Code == "NoSuchKey" {
			return nil
		}
		return fmt.Errorf("remove s3 object %q: %w", key, err)
	}
	return nil
}

// RemoveObjects 批量删除多个 S3 对象。
func (s *MinioStore) RemoveObjects(ctx context.Context, keys []string) error {
	if len(keys) == 0 {
		return nil
	}
	objectsCh := make(chan minio.ObjectInfo)
	go func() {
		defer close(objectsCh)
		for _, k := range keys {
			if k == "" {
				continue
			}
			select {
			case objectsCh <- minio.ObjectInfo{Key: k}:
			case <-ctx.Done():
				return
			}
		}
	}()

	var errs []error
	for rmErr := range s.internalClient.RemoveObjects(ctx, s.bucket, objectsCh, minio.RemoveObjectsOptions{}) {
		if rmErr.Err != nil {
			errResp := minio.ToErrorResponse(rmErr.Err)
			if errResp.StatusCode == http.StatusNotFound || errResp.Code == "NoSuchKey" {
				continue
			}
			errs = append(errs, fmt.Errorf("remove %q: %w", rmErr.ObjectName, rmErr.Err))
		}
	}
	return errors.Join(errs...)
}

// MemoryObjectStore 为单测与双设备 E2E 集成测试内置的内存 S3 模拟存储：
// 自带真实 httptest.Server 处理预签名 PUT/GET HTTP 请求，暴露原子请求计数器与可选下载延迟注入。
type MemoryObjectStore struct {
	srv      *httptest.Server
	secret   []byte
	mu       sync.RWMutex
	objects  map[string][]byte
	putByKey map[string]int64
	getByKey map[string]int64
	putReqs  atomic.Int64
	getReqs  atomic.Int64
	getDelay atomic.Int64 // nanoseconds
}

var _ ObjectStore = (*MemoryObjectStore)(nil)

// NewMemoryObjectStore 启动内置 HTTP 预签名端点的内存对象存储，使用完毕请调用 Close()。
func NewMemoryObjectStore() *MemoryObjectStore {
	secret := make([]byte, 32)
	_, _ = io.ReadFull(rand.Reader, secret)

	m := &MemoryObjectStore{
		secret:   secret,
		objects:  make(map[string][]byte),
		putByKey: make(map[string]int64),
		getByKey: make(map[string]int64),
	}
	m.srv = httptest.NewServer(http.HandlerFunc(m.handleHTTP))
	return m
}

// Close 关闭内置测试 HTTP 服务器。
func (m *MemoryObjectStore) Close() {
	if m.srv != nil {
		m.srv.Close()
	}
}

// URL 返回内置测试 HTTP 服务器根地址。
func (m *MemoryObjectStore) URL() string {
	return m.srv.URL
}

// SetGetDelay 设置 HTTP GET 下载响应的人为延迟（用于压测并发重叠与抗取消传染 singleflight）。
func (m *MemoryObjectStore) SetGetDelay(d time.Duration) {
	if d < 0 {
		d = 0
	}
	m.getDelay.Store(int64(d))
}

// PutRequests 返回服务端收到的有效预签名 HTTP PUT 请求总数。
func (m *MemoryObjectStore) PutRequests() int64 {
	return m.putReqs.Load()
}

// GetRequests 返回服务端收到的有效预签名 HTTP GET 请求总数。
func (m *MemoryObjectStore) GetRequests() int64 {
	return m.getReqs.Load()
}

// KeyPutRequests 返回指定对象 Key 的 HTTP PUT 次数。
func (m *MemoryObjectStore) KeyPutRequests(key string) int64 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.putByKey[key]
}

// KeyGetRequests 返回指定对象 Key 的 HTTP GET 次数。
func (m *MemoryObjectStore) KeyGetRequests(key string) int64 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.getByKey[key]
}

// HasObject 检查内存中是否存在指定对象 Key。
func (m *MemoryObjectStore) HasObject(key string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	_, ok := m.objects[key]
	return ok
}

// ObjectCount 返回当前内存中存活的对象总数。
func (m *MemoryObjectStore) ObjectCount() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.objects)
}

func (m *MemoryObjectStore) EnsureBucket(_ context.Context) error {
	return nil
}

func (m *MemoryObjectStore) PresignPut(ctx context.Context, key string, expiry time.Duration) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return m.presign(http.MethodPut, key, expiry)
}

func (m *MemoryObjectStore) PresignGet(ctx context.Context, key string, expiry time.Duration) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return m.presign(http.MethodGet, key, expiry)
}

func (m *MemoryObjectStore) presign(method, key string, expiry time.Duration) (string, error) {
	if key == "" {
		return "", errors.New("empty s3 object key")
	}
	if expiry <= 0 {
		expiry = 15 * time.Minute
	}
	expMs := strconv.FormatInt(time.Now().Add(expiry).UnixMilli(), 10)
	sig := m.sign(method, key, expMs)

	q := url.Values{}
	q.Set("expires", expMs)
	q.Set("sig", sig)

	escapedPath := "/objects/" + escapeObjectKey(key)
	return m.srv.URL + escapedPath + "?" + q.Encode(), nil
}

func (m *MemoryObjectStore) sign(method, key, expMs string) string {
	mac := hmac.New(sha256.New, m.secret)
	mac.Write([]byte(method))
	mac.Write([]byte("\n"))
	mac.Write([]byte(key))
	mac.Write([]byte("\n"))
	mac.Write([]byte(expMs))
	return hex.EncodeToString(mac.Sum(nil))
}

func escapeObjectKey(key string) string {
	segs := strings.Split(key, "/")
	for i, seg := range segs {
		segs[i] = url.PathEscape(seg)
	}
	return strings.Join(segs, "/")
}

func (m *MemoryObjectStore) handleHTTP(w http.ResponseWriter, r *http.Request) {
	const prefix = "/objects/"
	rawPath := r.URL.EscapedPath()
	if !strings.HasPrefix(rawPath, prefix) {
		http.NotFound(w, r)
		return
	}
	segs := strings.Split(strings.TrimPrefix(rawPath, prefix), "/")
	for i, seg := range segs {
		unescaped, err := url.PathUnescape(seg)
		if err != nil {
			http.Error(w, "bad object key", http.StatusBadRequest)
			return
		}
		segs[i] = unescaped
	}
	key := strings.Join(segs, "/")
	if key == "" {
		http.Error(w, "empty object key", http.StatusBadRequest)
		return
	}

	if r.Method != http.MethodPut && r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	expStr := r.URL.Query().Get("expires")
	sigHex := r.URL.Query().Get("sig")
	expMs, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil || time.Now().UnixMilli() > expMs {
		http.Error(w, "presigned url expired", http.StatusForbidden)
		return
	}
	expectedSig, _ := hex.DecodeString(m.sign(r.Method, key, expStr))
	gotSig, err := hex.DecodeString(sigHex)
	if err != nil || !hmac.Equal(gotSig, expectedSig) {
		http.Error(w, "invalid presigned signature", http.StatusForbidden)
		return
	}

	switch r.Method {
	case http.MethodPut:
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "read upload body failed", http.StatusBadRequest)
			return
		}
		m.putReqs.Add(1)
		m.mu.Lock()
		m.objects[key] = bytes.Clone(body)
		m.putByKey[key]++
		m.mu.Unlock()
		w.WriteHeader(http.StatusOK)

	case http.MethodGet:
		m.getReqs.Add(1)
		m.mu.Lock()
		m.getByKey[key]++
		data, ok := m.objects[key]
		m.mu.Unlock()

		if delay := time.Duration(m.getDelay.Load()); delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-timer.C:
			case <-r.Context().Done():
				timer.Stop()
				return
			}
		}

		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)
	}
}

func (m *MemoryObjectStore) StatObject(ctx context.Context, key string) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	m.mu.RLock()
	data, ok := m.objects[key]
	m.mu.RUnlock()
	if !ok {
		return 0, ErrObjectNotFound
	}
	return int64(len(data)), nil
}

func (m *MemoryObjectStore) RemoveObject(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	delete(m.objects, key)
	m.mu.Unlock()
	return nil
}

func (m *MemoryObjectStore) RemoveObjects(ctx context.Context, keys []string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	for _, k := range keys {
		delete(m.objects, k)
	}
	m.mu.Unlock()
	return nil
}
