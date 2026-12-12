//go:build linux

package linux

import (
	"bufio"
	"bytes"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"clipgear/internal/platform"
)

type desktopAppMeta struct {
	DesktopID string
	Name      string
	Icon      string
	ExecBase  string
	WMClass   string
}

func defaultDesktopApplicationDirs() []string {
	var dirs []string
	add := func(p string) {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			return
		}
		clean := filepath.Clean(trimmed)
		for _, existing := range dirs {
			if existing == clean {
				return
			}
		}
		dirs = append(dirs, clean)
	}

	if dataHome := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); dataHome != "" {
		add(filepath.Join(dataHome, "applications"))
	} else if home, err := os.UserHomeDir(); err == nil && home != "" {
		add(filepath.Join(home, ".local", "share", "applications"))
	}

	xdgDataDirs := strings.TrimSpace(os.Getenv("XDG_DATA_DIRS"))
	if xdgDataDirs == "" {
		xdgDataDirs = "/usr/local/share:/usr/share"
	}
	for _, part := range filepath.SplitList(xdgDataDirs) {
		add(filepath.Join(part, "applications"))
	}
	add("/var/lib/flatpak/exports/share/applications")
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		add(filepath.Join(home, ".local", "share", "flatpak", "exports", "share", "applications"))
	}
	add("/var/lib/snapd/desktop/applications")
	return dirs
}

func defaultIconBaseDirs() []string {
	var dirs []string
	add := func(p string) {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			return
		}
		clean := filepath.Clean(trimmed)
		for _, existing := range dirs {
			if existing == clean {
				return
			}
		}
		dirs = append(dirs, clean)
	}

	if dataHome := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); dataHome != "" {
		add(filepath.Join(dataHome, "icons"))
	} else if home, err := os.UserHomeDir(); err == nil && home != "" {
		add(filepath.Join(home, ".local", "share", "icons"))
		add(filepath.Join(home, ".icons"))
	}

	xdgDataDirs := strings.TrimSpace(os.Getenv("XDG_DATA_DIRS"))
	if xdgDataDirs == "" {
		xdgDataDirs = "/usr/local/share:/usr/share"
	}
	for _, part := range filepath.SplitList(xdgDataDirs) {
		add(filepath.Join(part, "icons"))
	}
	add("/var/lib/flatpak/exports/share/icons")
	add("/usr/share/pixmaps")
	return dirs
}

func parseDesktopEntryFile(path string) (desktopAppMeta, bool) {
	f, err := os.Open(path)
	if err != nil {
		return desktopAppMeta{}, false
	}
	defer f.Close()

	base := filepath.Base(path)
	desktopID := strings.TrimSuffix(base, ".desktop")

	var (
		inDesktopEntry bool
		nameDefault    string
		nameZh         string
		icon           string
		execLine       string
		wmClass        string
		noDisplay      bool
	)

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			inDesktopEntry = line == "[Desktop Entry]"
			continue
		}
		if !inDesktopEntry {
			continue
		}
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:eq])
		val := strings.TrimSpace(line[eq+1:])
		switch key {
		case "Name":
			if nameDefault == "" {
				nameDefault = val
			}
		case "Name[zh_CN]", "Name[zh]":
			if nameZh == "" {
				nameZh = val
			}
		case "Icon":
			icon = val
		case "Exec":
			execLine = val
		case "StartupWMClass":
			wmClass = val
		case "NoDisplay":
			noDisplay = strings.EqualFold(val, "true")
		}
	}

	name := nameZh
	if name == "" {
		name = nameDefault
	}
	if name == "" && icon == "" {
		return desktopAppMeta{}, false
	}
	_ = noDisplay

	var execBase string
	if execLine != "" {
		fields := strings.Fields(execLine)
		for _, tok := range fields {
			if tok == "env" || strings.Contains(tok, "=") || tok == "uwsm" || tok == "app" || tok == "--" {
				continue
			}
			cleanTok := strings.Trim(tok, `"'`)
			if cleanTok != "" && !strings.HasPrefix(cleanTok, "%") {
				execBase = filepath.Base(cleanTok)
				break
			}
		}
	}

	return desktopAppMeta{
		DesktopID: desktopID,
		Name:      name,
		Icon:      icon,
		ExecBase:  execBase,
		WMClass:   wmClass,
	}, true
}

func (a *Adapter) ensureDesktopIndexLoaded() {
	a.appCacheMu.Lock()
	defer a.appCacheMu.Unlock()
	if a.desktopReady {
		return
	}
	a.desktopReady = true

	dirs := a.desktopDirsOverride
	if len(dirs) == 0 {
		dirs = defaultDesktopApplicationDirs()
	}

	registerKey := func(rawKey string, meta desktopAppMeta) {
		k := strings.ToLower(strings.TrimSpace(rawKey))
		if k == "" {
			return
		}
		if _, exists := a.desktopIndex[k]; !exists {
			a.desktopIndex[k] = meta
		}
	}

	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, ent := range entries {
			if ent.IsDir() || !strings.HasSuffix(strings.ToLower(ent.Name()), ".desktop") {
				continue
			}
			meta, ok := parseDesktopEntryFile(filepath.Join(dir, ent.Name()))
			if !ok {
				continue
			}
			registerKey(meta.DesktopID, meta)
			if idx := strings.LastIndexByte(meta.DesktopID, '.'); idx >= 0 && idx+1 < len(meta.DesktopID) {
				registerKey(meta.DesktopID[idx+1:], meta)
			}
			registerKey(meta.WMClass, meta)
			registerKey(meta.ExecBase, meta)
		}
	}
}

func (a *Adapter) lookupDesktopMeta(appID string) (desktopAppMeta, bool) {
	a.ensureDesktopIndexLoaded()
	key := strings.ToLower(strings.TrimSpace(strings.TrimSuffix(appID, ".desktop")))
	if key == "" {
		return desktopAppMeta{}, false
	}
	a.appCacheMu.Lock()
	defer a.appCacheMu.Unlock()
	if meta, ok := a.desktopIndex[key]; ok {
		return meta, true
	}
	if idx := strings.LastIndexByte(key, '.'); idx >= 0 && idx+1 < len(key) {
		if meta, ok := a.desktopIndex[key[idx+1:]]; ok {
			return meta, true
		}
	}
	return desktopAppMeta{}, false
}

func readProcExeName(pid int) string {
	if pid <= 0 {
		return ""
	}
	pidStr := strconv.Itoa(pid)
	if link, err := os.Readlink(filepath.Join("/proc", pidStr, "exe")); err == nil && link != "" {
		// Strip " (deleted)" suffix if binary was upgraded while running.
		clean := strings.TrimSuffix(link, " (deleted)")
		base := filepath.Base(clean)
		if base != "" && base != "." && base != "/" {
			return base
		}
	}
	if comm, err := os.ReadFile(filepath.Join("/proc", pidStr, "comm")); err == nil {
		if trimmed := strings.TrimSpace(string(comm)); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func prettifyLinuxAppID(appID string) string {
	s := strings.TrimSpace(appID)
	if s == "" {
		return ""
	}
	if idx := strings.LastIndexByte(s, '.'); idx >= 0 && idx+1 < len(s) {
		tail := s[idx+1:]
		if !strings.EqualFold(tail, "desktop") && !strings.EqualFold(tail, "app") && !strings.EqualFold(tail, "application") {
			s = tail
		}
	}
	if len(s) > 0 && s[0] >= 'a' && s[0] <= 'z' {
		return strings.ToUpper(s[:1]) + s[1:]
	}
	return s
}

func (a *Adapter) resolveAppInfo(rawClass string, pid int) *platform.AppInfo {
	appID := strings.TrimSpace(rawClass)
	if appID == "" && pid > 0 {
		appID = readProcExeName(pid)
	}
	if appID == "" {
		return &platform.AppInfo{}
	}
	if meta, ok := a.lookupDesktopMeta(appID); ok && meta.Name != "" {
		return &platform.AppInfo{
			BundleID: appID,
			Name:     meta.Name,
		}
	}
	if pid > 0 {
		if exeBase := readProcExeName(pid); exeBase != "" {
			if meta, ok := a.lookupDesktopMeta(exeBase); ok && meta.Name != "" {
				return &platform.AppInfo{
					BundleID: appID,
					Name:     meta.Name,
				}
			}
		}
	}
	return &platform.AppInfo{
		BundleID: appID,
		Name:     prettifyLinuxAppID(appID),
	}
}

func (a *Adapter) FrontmostApp() (*platform.AppInfo, error) {
	// 1. Hyprland fast Unix IPC
	if a.hypr != nil && a.hypr.Available() {
		win, err := a.hypr.ActiveWindow()
		if err == nil && win != nil {
			cls := strings.TrimSpace(win.Class)
			if cls == "" {
				cls = strings.TrimSpace(win.InitialClass)
			}
			return a.resolveAppInfo(cls, win.PID), nil
		}
	}

	// 2. X11 fallback via xdotool / xprop
	if a.isX11Session() && a.hasCommand("xdotool") {
		if rawWin, err := a.runCmd("xdotool", nil, "getactivewindow"); err == nil {
			winID := strings.TrimSpace(string(rawWin))
			if winID != "" {
				var pid int
				if rawPID, pErr := a.runCmd("xdotool", nil, "getwindowpid", winID); pErr == nil {
					pid, _ = strconv.Atoi(strings.TrimSpace(string(rawPID)))
				}
				var wmClass string
				if rawCls, cErr := a.runCmd("xdotool", nil, "getwindowclassname", winID); cErr == nil {
					wmClass = strings.TrimSpace(string(rawCls))
				}
				return a.resolveAppInfo(wmClass, pid), nil
			}
		}
	}

	return &platform.AppInfo{}, nil
}

func isValidPNGBytes(raw []byte) bool {
	if len(raw) <= 8 || !bytes.Equal(raw[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
		return false
	}
	_, err := png.DecodeConfig(bytes.NewReader(raw))
	return err == nil
}

func (a *Adapter) tryLoadOrConvertIconFile(iconPath string) []byte {
	ext := strings.ToLower(filepath.Ext(iconPath))
	switch ext {
	case ".png":
		if raw, err := os.ReadFile(iconPath); err == nil && isValidPNGBytes(raw) {
			return raw
		}
	case ".svg", ".svgz":
		if a.hasCommand("rsvg-convert") {
			if raw, err := a.runCmd("rsvg-convert", nil, "-w", "128", "-h", "128", "-f", "png", iconPath); err == nil && isValidPNGBytes(raw) {
				return raw
			}
		}
		if a.hasCommand("magick") {
			if raw, err := a.runCmd("magick", nil, "-background", "none", iconPath, "-resize", "128x128", "png:-"); err == nil && isValidPNGBytes(raw) {
				return raw
			}
		}
	}
	return nil
}

func (a *Adapter) ExtractAppIconPNG(bundleID string) ([]byte, error) {
	trimmed := strings.TrimSpace(bundleID)
	if trimmed == "" || !utf8.ValidString(trimmed) {
		return nil, nil
	}

	iconNames := []string{}
	addCandidate := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" {
			return
		}
		for _, ex := range iconNames {
			if ex == s {
				return
			}
		}
		iconNames = append(iconNames, s)
	}

	if meta, ok := a.lookupDesktopMeta(trimmed); ok && meta.Icon != "" {
		addCandidate(meta.Icon)
	}
	addCandidate(trimmed)
	addCandidate(strings.ToLower(trimmed))
	if idx := strings.LastIndexByte(trimmed, '.'); idx >= 0 && idx+1 < len(trimmed) {
		addCandidate(trimmed[idx+1:])
		addCandidate(strings.ToLower(trimmed[idx+1:]))
	}

	// Direct absolute path check first (some .desktop entries specify Icon=/path/to/icon.png).
	for _, cand := range iconNames {
		if filepath.IsAbs(cand) {
			if raw := a.tryLoadOrConvertIconFile(cand); len(raw) > 0 {
				return raw, nil
			}
		}
	}

	iconBaseDirs := a.iconDirsOverride
	if len(iconBaseDirs) == 0 {
		iconBaseDirs = defaultIconBaseDirs()
	}

	themes := []string{"hicolor", "Papirus", "Adwaita", "breeze"}
	sizes := []string{"128x128", "256x256", "96x96", "64x64", "48x48", "512x512", "32x32"}

	// Pass 1: exact PNG icon in theme directories or pixmaps
	for _, name := range iconNames {
		stem := strings.TrimSuffix(strings.TrimSuffix(name, ".png"), ".svg")
		for _, baseDir := range iconBaseDirs {
			if filepath.Base(baseDir) == "pixmaps" {
				if raw := a.tryLoadOrConvertIconFile(filepath.Join(baseDir, stem+".png")); len(raw) > 0 {
					return raw, nil
				}
				continue
			}
			for _, theme := range themes {
				for _, sz := range sizes {
					for _, sub := range []string{"apps", " scalable"} {
						if sub == " scalable" {
							continue
						}
						p := filepath.Join(baseDir, theme, sz, sub, stem+".png")
						if raw := a.tryLoadOrConvertIconFile(p); len(raw) > 0 {
							return raw, nil
						}
					}
				}
			}
		}
	}

	// Pass 2: SVG scalable fallback if rsvg-convert / magick is available
	for _, name := range iconNames {
		stem := strings.TrimSuffix(strings.TrimSuffix(name, ".png"), ".svg")
		for _, baseDir := range iconBaseDirs {
			if filepath.Base(baseDir) == "pixmaps" {
				if raw := a.tryLoadOrConvertIconFile(filepath.Join(baseDir, stem+".svg")); len(raw) > 0 {
					return raw, nil
				}
				continue
			}
			for _, theme := range themes {
				p := filepath.Join(baseDir, theme, "scalable", "apps", stem+".svg")
				if raw := a.tryLoadOrConvertIconFile(p); len(raw) > 0 {
					return raw, nil
				}
			}
		}
	}

	return nil, nil
}
