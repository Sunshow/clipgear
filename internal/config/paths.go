package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type DataPaths struct {
	Root              string
	DBPath            string
	ConfigPath        string
	BlobsDir          string
	ThumbsDir         string
	IconsDir          string
	StagedFilesDir    string
	CaptureStagingDir string
	LogsDir           string
}

func ResolveDataPaths() (*DataPaths, error) {
	root := strings.TrimSpace(os.Getenv("CLIPGEAR_DATA_DIR"))
	if root == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			return nil, fmt.Errorf("resolve user config dir: %w", err)
		}
		root = filepath.Join(base, "ClipGear")
	}

	p := &DataPaths{
		Root:              root,
		DBPath:            filepath.Join(root, "clipgear.db"),
		ConfigPath:        filepath.Join(root, "config.json"),
		BlobsDir:          filepath.Join(root, "blobs"),
		ThumbsDir:         filepath.Join(root, "thumbs"),
		IconsDir:          filepath.Join(root, "icons"),
		StagedFilesDir:    filepath.Join(root, "staged_files"),
		CaptureStagingDir: filepath.Join(root, "capture_staging"),
		LogsDir:           filepath.Join(root, "logs"),
	}

	for _, d := range []string{p.Root, p.BlobsDir, p.ThumbsDir, p.IconsDir, p.StagedFilesDir, p.CaptureStagingDir, p.LogsDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return nil, fmt.Errorf("mkdir %s: %w", d, err)
		}
	}
	return p, nil
}
