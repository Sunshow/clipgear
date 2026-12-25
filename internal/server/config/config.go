package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// RegistrationMode 定义服务端新账号注册开放策略。
type RegistrationMode string

const (
	RegistrationModeOpen       RegistrationMode = "open"
	RegistrationModeInviteCode RegistrationMode = "invite_code"
	RegistrationModeClosed     RegistrationMode = "closed"
)

// IsValid 校验注册策略枚举是否合法。
func (m RegistrationMode) IsValid() bool {
	switch m {
	case RegistrationModeOpen, RegistrationModeInviteCode, RegistrationModeClosed:
		return true
	default:
		return false
	}
}

// StorageDriver 定义服务端大对象二进制存储后端类型。
type StorageDriver string

const (
	StorageDriverLocal StorageDriver = "local"
	StorageDriverS3    StorageDriver = "s3"
	StorageDriverR2    StorageDriver = "r2"
)

// IsValid 校验存储驱动枚举是否合法。
func (d StorageDriver) IsValid() bool {
	return d == StorageDriverLocal || d == StorageDriverS3 || d == StorageDriverR2
}

// IsCloudflareR2Endpoint 判断端点是否为 Cloudflare R2 官方 S3 兼容域名。
func IsCloudflareR2Endpoint(endpoint string) bool {
	trimmed := strings.ToLower(strings.TrimSpace(endpoint))
	trimmed = strings.TrimPrefix(trimmed, "https://")
	trimmed = strings.TrimPrefix(trimmed, "http://")
	trimmed = strings.TrimRight(trimmed, "/")
	if idx := strings.IndexByte(trimmed, ':'); idx >= 0 {
		trimmed = trimmed[:idx]
	}
	return strings.HasSuffix(trimmed, ".r2.cloudflarestorage.com")
}

const (
	DefaultListenAddr             = ":8090"
	DefaultUserQuotaMB      int64 = 1024
	DefaultMaxSingleBlobMB  int64 = 64
	DefaultTombstoneDays          = 60
	DefaultLocalStorageDir        = "./data/blobs"
	DefaultS3Region               = "us-east-1"
	DefaultS3Bucket               = "clipgear"
	MinJWTSecretBytes             = 32
	bytesPerMB              int64 = 1024 * 1024
)

// ServeConfig 为 clipgear-server serve 运行完整同步服务所需的配置。
type ServeConfig struct {
	ListenAddr             string
	DatabaseURL            string
	JWTSecret              []byte
	RegistrationMode       RegistrationMode
	DefaultUserQuotaMB     int64
	DefaultUserQuotaBytes  int64
	MaxSingleBlobMB        int64
	MaxSingleBlobBytes     int64
	TombstoneRetentionDays int

	StorageDriver   StorageDriver
	LocalStorageDir string
	PublicBaseURL   string

	S3Endpoint       string
	S3PublicEndpoint string
	S3Region         string
	S3Bucket         string
	S3AccessKey      string
	S3SecretKey      string
	S3UseSSL         bool
	S3PathStyle      bool
}

// Validate 校验 ServeConfig 所有必填字段与数值边界。
func (c *ServeConfig) Validate() error {
	if c == nil {
		return errors.New("nil server config")
	}
	if strings.TrimSpace(c.ListenAddr) == "" {
		return errors.New("LISTEN_ADDR must not be empty")
	}
	if strings.TrimSpace(c.DatabaseURL) == "" {
		return errors.New("DATABASE_URL is required")
	}
	if len(c.JWTSecret) < MinJWTSecretBytes {
		return fmt.Errorf("JWT_SECRET must be at least %d bytes (got %d)", MinJWTSecretBytes, len(c.JWTSecret))
	}
	if !c.RegistrationMode.IsValid() {
		return fmt.Errorf("invalid REGISTRATION_MODE %q (expected open, invite_code, or closed)", c.RegistrationMode)
	}
	if c.DefaultUserQuotaMB <= 0 {
		return fmt.Errorf("DEFAULT_USER_QUOTA_MB must be positive (got %d)", c.DefaultUserQuotaMB)
	}
	if c.MaxSingleBlobMB <= 0 {
		return fmt.Errorf("MAX_SINGLE_BLOB_MB must be positive (got %d)", c.MaxSingleBlobMB)
	}
	if c.TombstoneRetentionDays <= 0 {
		return fmt.Errorf("TOMBSTONE_RETENTION_DAYS must be positive (got %d)", c.TombstoneRetentionDays)
	}

	driver := c.StorageDriver
	if driver == "" {
		if strings.TrimSpace(c.S3Endpoint) != "" {
			driver = StorageDriverS3
		} else {
			driver = StorageDriverLocal
		}
		c.StorageDriver = driver
	}
	if !driver.IsValid() {
		return fmt.Errorf("invalid STORAGE_DRIVER %q (expected local, s3, or r2)", driver)
	}

	if driver == StorageDriverLocal {
		if strings.TrimSpace(c.LocalStorageDir) == "" {
			return errors.New("LOCAL_STORAGE_DIR must not be empty when STORAGE_DRIVER=local")
		}
		return nil
	}

	if strings.TrimSpace(c.S3Endpoint) == "" {
		return errors.New("S3_ENDPOINT is required when STORAGE_DRIVER=s3")
	}
	if strings.TrimSpace(c.S3PublicEndpoint) == "" {
		return errors.New("S3_PUBLIC_ENDPOINT must not be empty")
	}
	if strings.TrimSpace(c.S3Region) == "" {
		return errors.New("S3_REGION must not be empty")
	}
	if strings.TrimSpace(c.S3Bucket) == "" {
		return errors.New("S3_BUCKET is required")
	}
	if strings.TrimSpace(c.S3AccessKey) == "" {
		return errors.New("S3_ACCESS_KEY is required")
	}
	if strings.TrimSpace(c.S3SecretKey) == "" {
		return errors.New("S3_SECRET_KEY is required")
	}
	return nil
}

// AdminConfig 为 clipgear-server admin 运维子命令所需的轻量配置（仅依赖数据库连接，无需 S3 或 JWT 密钥）。
type AdminConfig struct {
	DatabaseURL           string
	DefaultUserQuotaMB    int64
	DefaultUserQuotaBytes int64
}

// LoadServeConfig 从进程环境变量加载并校验完整服务端配置。
func LoadServeConfig() (*ServeConfig, error) {
	return ParseServeConfig(os.Getenv)
}

// ParseServeConfig 从自定义环境变量读取函数解析并校验完整服务端配置。
func ParseServeConfig(getenv func(string) string) (*ServeConfig, error) {
	quotaMB, err := parsePositiveInt64(getenv, "DEFAULT_USER_QUOTA_MB", DefaultUserQuotaMB)
	if err != nil {
		return nil, err
	}
	maxBlobMB, err := parsePositiveInt64(getenv, "MAX_SINGLE_BLOB_MB", DefaultMaxSingleBlobMB)
	if err != nil {
		return nil, err
	}
	tombstoneDays, err := parsePositiveInt64(getenv, "TOMBSTONE_RETENTION_DAYS", int64(DefaultTombstoneDays))
	if err != nil {
		return nil, err
	}
	useSSL, err := parseBool(getenv, "S3_USE_SSL", true)
	if err != nil {
		return nil, err
	}
	pathStyle, err := parseBool(getenv, "S3_PATH_STYLE", true)
	if err != nil {
		return nil, err
	}

	s3Endpoint := strings.TrimSpace(getenv("S3_ENDPOINT"))
	cfAccountID := strings.TrimSpace(getenv("CF_ACCOUNT_ID"))
	if s3Endpoint == "" && cfAccountID != "" {
		s3Endpoint = fmt.Sprintf("https://%s.r2.cloudflarestorage.com", cfAccountID)
	}
	s3PublicEndpoint := strings.TrimSpace(getenv("S3_PUBLIC_ENDPOINT"))
	if s3PublicEndpoint == "" {
		s3PublicEndpoint = s3Endpoint
	}

	rawDriver := strings.ToLower(strings.TrimSpace(getenv("STORAGE_DRIVER")))
	var driver StorageDriver
	switch rawDriver {
	case "", "auto":
		if s3Endpoint != "" {
			if IsCloudflareR2Endpoint(s3Endpoint) {
				driver = StorageDriverR2
			} else {
				driver = StorageDriverS3
			}
		} else {
			driver = StorageDriverLocal
		}
	case "cf-r2", "cloudflare-r2":
		driver = StorageDriverR2
	default:
		driver = StorageDriver(rawDriver)
	}

	s3Region := strings.TrimSpace(getenv("S3_REGION"))
	if s3Region == "" {
		if driver == StorageDriverR2 || IsCloudflareR2Endpoint(s3Endpoint) {
			s3Region = "auto"
		} else {
			s3Region = DefaultS3Region
		}
	}
	s3Bucket := envOrDefault(getenv, "S3_BUCKET", strings.TrimSpace(getenv("R2_BUCKET")))
	if s3Bucket == "" {
		s3Bucket = DefaultS3Bucket
	}
	s3AccessKey := strings.TrimSpace(getenv("S3_ACCESS_KEY"))
	if s3AccessKey == "" {
		s3AccessKey = strings.TrimSpace(getenv("R2_ACCESS_KEY_ID"))
	}
	s3SecretKey := getenv("S3_SECRET_KEY")
	if s3SecretKey == "" {
		s3SecretKey = getenv("R2_SECRET_ACCESS_KEY")
	}

	publicBaseURL := strings.TrimRight(strings.TrimSpace(getenv("PUBLIC_BASE_URL")), "/")

	cfg := &ServeConfig{
		ListenAddr:             envOrDefault(getenv, "LISTEN_ADDR", DefaultListenAddr),
		DatabaseURL:            strings.TrimSpace(getenv("DATABASE_URL")),
		JWTSecret:              []byte(getenv("JWT_SECRET")),
		RegistrationMode:       RegistrationMode(envOrDefault(getenv, "REGISTRATION_MODE", string(RegistrationModeInviteCode))),
		DefaultUserQuotaMB:     quotaMB,
		DefaultUserQuotaBytes:  quotaMB * bytesPerMB,
		MaxSingleBlobMB:        maxBlobMB,
		MaxSingleBlobBytes:     maxBlobMB * bytesPerMB,
		TombstoneRetentionDays: int(tombstoneDays),
		StorageDriver:          driver,
		LocalStorageDir:        envOrDefault(getenv, "LOCAL_STORAGE_DIR", DefaultLocalStorageDir),
		PublicBaseURL:          publicBaseURL,
		S3Endpoint:             s3Endpoint,
		S3PublicEndpoint:       s3PublicEndpoint,
		S3Region:               s3Region,
		S3Bucket:               s3Bucket,
		S3AccessKey:            s3AccessKey,
		S3SecretKey:            s3SecretKey,
		S3UseSSL:               useSSL,
		S3PathStyle:            pathStyle,
	}

	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

// LoadAdminConfig 从进程环境变量加载运维 CLI 配置（仅要求 DATABASE_URL）。
func LoadAdminConfig() (*AdminConfig, error) {
	return ParseAdminConfig(os.Getenv)
}

// ParseAdminConfig 从自定义环境变量读取函数解析运维 CLI 配置。
func ParseAdminConfig(getenv func(string) string) (*AdminConfig, error) {
	dbURL := strings.TrimSpace(getenv("DATABASE_URL"))
	if dbURL == "" {
		return nil, errors.New("DATABASE_URL is required")
	}
	quotaMB, err := parsePositiveInt64(getenv, "DEFAULT_USER_QUOTA_MB", DefaultUserQuotaMB)
	if err != nil {
		return nil, err
	}
	return &AdminConfig{
		DatabaseURL:           dbURL,
		DefaultUserQuotaMB:    quotaMB,
		DefaultUserQuotaBytes: quotaMB * bytesPerMB,
	}, nil
}

func envOrDefault(getenv func(string) string, key, def string) string {
	if v := strings.TrimSpace(getenv(key)); v != "" {
		return v
	}
	return def
}

func parsePositiveInt64(getenv func(string) string, key string, def int64) (int64, error) {
	raw := strings.TrimSpace(getenv(key))
	if raw == "" {
		return def, nil
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || v <= 0 {
		return 0, fmt.Errorf("invalid %s=%q: must be a positive integer", key, raw)
	}
	return v, nil
}

func parseBool(getenv func(string) string, key string, def bool) (bool, error) {
	raw := strings.TrimSpace(getenv(key))
	if raw == "" {
		return def, nil
	}
	v, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("invalid %s=%q: must be a boolean", key, raw)
	}
	return v, nil
}
