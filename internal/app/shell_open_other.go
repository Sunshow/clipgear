//go:build !windows

package app

import (
	"context"
	"errors"
	"net/url"
	"path/filepath"
	"runtime"
	"time"

	"github.com/godbus/dbus/v5"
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
	if runtime.GOOS == "linux" {
		if revealViaFreedesktopFileManager(absPaths) == nil {
			return nil
		}
	}
	return startAndReapCommand("xdg-open", filepath.Dir(first))
}

func revealViaFreedesktopFileManager(absPaths []string) error {
	uris := make([]string, 0, len(absPaths))
	for _, p := range absPaths {
		clean := filepath.Clean(p)
		if clean == "" || clean == "." {
			continue
		}
		u := url.URL{Scheme: "file", Path: filepath.ToSlash(clean)}
		uris = append(uris, u.String())
	}
	if len(uris) == 0 {
		return errors.New("empty file URI list")
	}
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return err
	}
	defer conn.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 600*time.Millisecond)
	defer cancel()
	obj := conn.Object("org.freedesktop.FileManager1", dbus.ObjectPath("/org/freedesktop/FileManager1"))
	return obj.CallWithContext(ctx, "org.freedesktop.FileManager1.ShowItems", 0, uris, "").Err
}
