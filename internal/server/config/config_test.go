package config_test

import (
	"testing"

	"clipgear/internal/server/config"
)

func TestParseServeConfig_DefaultsToLocalWhenS3Omitted(t *testing.T) {
	env := map[string]string{
		"DATABASE_URL": "postgres://clipgear:pass@localhost:5432/clipgear?sslmode=disable",
		"JWT_SECRET":   "0123456789abcdef0123456789abcdef",
	}
	cfg, err := config.ParseServeConfig(func(k string) string { return env[k] })
	if err != nil {
		t.Fatalf("expected ParseServeConfig without S3_* to succeed in local mode, got: %v", err)
	}
	if cfg.StorageDriver != config.StorageDriverLocal {
		t.Fatalf("expected StorageDriver=%q, got %q", config.StorageDriverLocal, cfg.StorageDriver)
	}
	if cfg.LocalStorageDir != config.DefaultLocalStorageDir {
		t.Fatalf("expected LocalStorageDir=%q, got %q", config.DefaultLocalStorageDir, cfg.LocalStorageDir)
	}
}

func TestParseServeConfig_AutoSwitchesToS3AndValidatesS3Creds(t *testing.T) {
	baseEnv := map[string]string{
		"DATABASE_URL": "postgres://clipgear:pass@localhost:5432/clipgear?sslmode=disable",
		"JWT_SECRET":   "0123456789abcdef0123456789abcdef",
		"S3_ENDPOINT":  "rustfs.example.com:9000",
	}
	// 提供了 S3_ENDPOINT 但漏了密钥时应报错
	if _, err := config.ParseServeConfig(func(k string) string { return baseEnv[k] }); err == nil {
		t.Fatal("expected missing S3 credentials error when S3_ENDPOINT is set")
	}

	baseEnv["S3_ACCESS_KEY"] = "ak"
	baseEnv["S3_SECRET_KEY"] = "sk"
	cfg, err := config.ParseServeConfig(func(k string) string { return baseEnv[k] })
	if err != nil {
		t.Fatalf("expected valid S3 config to succeed, got: %v", err)
	}
	if cfg.StorageDriver != config.StorageDriverS3 {
		t.Fatalf("expected StorageDriver=%q, got %q", config.StorageDriverS3, cfg.StorageDriver)
	}

	// 显式指定 STORAGE_DRIVER=local 时即使未配 S3 甚至有残留 S3 变量也走本地磁盘
	localEnv := map[string]string{
		"DATABASE_URL":      "postgres://clipgear:pass@localhost:5432/clipgear?sslmode=disable",
		"JWT_SECRET":        "0123456789abcdef0123456789abcdef",
		"STORAGE_DRIVER":    "local",
		"LOCAL_STORAGE_DIR": "/data/clipgear-blobs",
		"PUBLIC_BASE_URL":   "https://sync.example.com/",
	}
	localCfg, err := config.ParseServeConfig(func(k string) string { return localEnv[k] })
	if err != nil {
		t.Fatalf("expected explicit local driver config to succeed, got: %v", err)
	}
	if localCfg.StorageDriver != config.StorageDriverLocal || localCfg.LocalStorageDir != "/data/clipgear-blobs" {
		t.Fatalf("unexpected localCfg: %+v", localCfg)
	}
	if localCfg.PublicBaseURL != "https://sync.example.com" {
		t.Fatalf("expected trailing slash trimmed on PublicBaseURL, got %q", localCfg.PublicBaseURL)
	}
}

func TestParseServeConfig_CloudflareR2FreeTierConvenienceEnv(t *testing.T) {
	r2Env := map[string]string{
		"DATABASE_URL":         "postgres://clipgear:pass@localhost:5432/clipgear?sslmode=disable",
		"JWT_SECRET":           "0123456789abcdef0123456789abcdef",
		"CF_ACCOUNT_ID":        "demoaccount12345",
		"R2_BUCKET":            "clipgear-free",
		"R2_ACCESS_KEY_ID":     "r2-ak",
		"R2_SECRET_ACCESS_KEY": "r2-sk",
	}
	cfg, err := config.ParseServeConfig(func(k string) string { return r2Env[k] })
	if err != nil {
		t.Fatalf("ParseServeConfig(Cloudflare R2) error = %v", err)
	}
	if cfg.StorageDriver != config.StorageDriverR2 {
		t.Fatalf("expected StorageDriver=%q, got %q", config.StorageDriverR2, cfg.StorageDriver)
	}
	if cfg.S3Endpoint != "https://demoaccount12345.r2.cloudflarestorage.com" {
		t.Fatalf("unexpected R2 S3Endpoint: %q", cfg.S3Endpoint)
	}
	if cfg.S3Region != "auto" {
		t.Fatalf("expected S3Region='auto' for Cloudflare R2, got %q", cfg.S3Region)
	}
	if cfg.S3Bucket != "clipgear-free" || cfg.S3AccessKey != "r2-ak" || cfg.S3SecretKey != "r2-sk" {
		t.Fatalf("unexpected R2 bucket/creds: bucket=%q ak=%q", cfg.S3Bucket, cfg.S3AccessKey)
	}
}
