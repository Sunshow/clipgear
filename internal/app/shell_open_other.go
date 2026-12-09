//go:build !windows

package app

import (
	"errors"
	"path/filepath"
	"runtime"
)

func platformOpenBrowserURL(openCmd string, cleanURL string) error {
	if openCmd != "" {
		return startAndReapCommand(openCmd, cleanURL)
	}
	if runtime.GOOS == "darwin" {
		return startAndReapCommand("open", cleanURL)
	}
	return startAndReapCommand("xdg-open", cleanURL)
}

func platformOpenLocalPath(openCmd string, absPath string) error {
	clean := filepath.Clean(absPath)
	if clean == "" || clean == "." {
		return errors.New("无效的本地文件路径")
	}
	if openCmd != "" {
		return startAndReapCommand(openCmd, clean)
	}
	if runtime.GOOS == "darwin" {
		return startAndReapCommand("open", clean)
	}
	return startAndReapCommand("xdg-open", clean)
}

func platformRevealLocalPaths(openCmd string, absPaths []string) error {
	if len(absPaths) == 0 {
		return errors.New("未找到可定位的文件路径")
	}
	first := filepath.Clean(absPaths[0])
	if openCmd != "" {
		return startAndReapCommand(openCmd, first)
	}
	if runtime.GOOS == "darwin" {
		primaryDir := filepath.Dir(first)
		args := make([]string, 0, len(absPaths)+1)
		args = append(args, "-R", first)
		for _, p := range absPaths[1:] {
			clean := filepath.Clean(p)
			if filepath.Dir(clean) == primaryDir {
				args = append(args, clean)
			}
		}
		return startAndReapCommand("open", args...)
	}
	return startAndReapCommand("xdg-open", filepath.Dir(first))
}
