//go:build linux

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	linuxplat "clipgear/internal/platform/linux"
)

type linuxRuntimePlatform struct {
	*linuxplat.Adapter
}

func newDesktopPlatform() desktopPlatform {
	return &linuxRuntimePlatform{Adapter: linuxplat.NewAdapter()}
}

func linuxInstanceKey(dataRoot string) string {
	norm := filepath.Clean(strings.TrimSpace(dataRoot))
	sum := sha256.Sum256([]byte(norm))
	return hex.EncodeToString(sum[:8])
}

func linuxInstanceSocketPath(dataRoot string) string {
	key := linuxInstanceKey(dataRoot)
	if xdgRun := strings.TrimSpace(os.Getenv("XDG_RUNTIME_DIR")); xdgRun != "" {
		cand := filepath.Join(xdgRun, "clipgear-"+key+".sock")
		if len(cand) < 100 {
			return cand
		}
	}
	return filepath.Join("/tmp", fmt.Sprintf("clipgear-%d-%s.sock", os.Getuid(), key))
}

func sendLinuxIPCMessage(sockPath string, msg string) bool {
	if strings.TrimSpace(msg) == "" {
		msg = "show"
	}
	for attempt := 0; attempt < 6; attempt++ {
		conn, err := net.DialTimeout("unix", sockPath, 300*time.Millisecond)
		if err == nil {
			_ = conn.SetDeadline(time.Now().Add(800 * time.Millisecond))
			_, wErr := io.WriteString(conn, msg+"\n")
			_ = conn.Close()
			if wErr == nil {
				return true
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	return false
}

func (p *linuxRuntimePlatform) AcquireSingleInstance(dataRoot string, onActivate func()) (func(), bool) {
	return p.AcquireSingleInstanceWithIPC(dataRoot, "", func(cmd string) {
		if onActivate != nil {
			onActivate()
		}
	})
}

func (p *linuxRuntimePlatform) AcquireSingleInstanceWithIPC(
	dataRoot string,
	initialForwardCmd string,
	onCommand func(cmd string),
) (func(), bool) {
	p.SetDataRoot(dataRoot)

	lockPath := filepath.Join(dataRoot, "instance.lock")
	_ = os.MkdirAll(filepath.Dir(lockPath), 0o755)
	lockFile, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return func() {}, false
	}

	sockPath := linuxInstanceSocketPath(dataRoot)
	if err := syscall.Flock(int(lockFile.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = lockFile.Close()
		cmdToSend := strings.TrimSpace(initialForwardCmd)
		if cmdToSend == "" {
			cmdToSend = "show"
		}
		sendLinuxIPCMessage(sockPath, cmdToSend)
		return func() {}, true
	}

	_ = os.Remove(sockPath)
	ln, lnErr := net.Listen("unix", sockPath)
	if lnErr == nil {
		_ = os.Chmod(sockPath, 0o600)
		go func() {
			for {
				conn, acceptErr := ln.Accept()
				if acceptErr != nil {
					return
				}
				go func(c net.Conn) {
					defer c.Close()
					_ = c.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
					raw, readErr := io.ReadAll(io.LimitReader(c, 512))
					if readErr != nil {
						return
					}
					cmd := strings.TrimSpace(string(raw))
					if cmd == "" {
						cmd = "show"
					}
					if p.Adapter != nil && p.Adapter.DispatchShortcutAction(cmd) {
						return
					}
					if onCommand != nil {
						onCommand(cmd)
					}
				}(conn)
			}
		}()
	}

	var releaseOnce sync.Once
	release := func() {
		releaseOnce.Do(func() {
			if ln != nil {
				_ = ln.Close()
			}
			_ = os.Remove(sockPath)
			_ = syscall.Flock(int(lockFile.Fd()), syscall.LOCK_UN)
			_ = lockFile.Close()
		})
	}
	return release, false
}
