//go:build linux

package linux

import (
	"bufio"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/godbus/dbus/v5"

	"clipgear/pkg/model"
)

const (
	fcitx5Service = "org.fcitx.Fcitx5"
	fcitx5Path    = dbus.ObjectPath("/controller")
	fcitx5If      = "org.fcitx.Fcitx.Controller1"
)

func parseFcitx5ConfiguredIMs(profilePath string) []string {
	f, err := os.Open(profilePath)
	if err != nil {
		return nil
	}
	defer f.Close()

	var out []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if !strings.HasPrefix(line, "Name=") {
			continue
		}
		val := strings.TrimSpace(strings.TrimPrefix(line, "Name="))
		if val == "" || strings.EqualFold(val, "Default") {
			continue
		}
		dup := false
		for _, ex := range out {
			if ex == val {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, val)
		}
	}
	return out
}

func friendlyFcitx5IMLabel(imName string) (label string, isASCII bool) {
	lower := strings.ToLower(strings.TrimSpace(imName))
	if strings.HasPrefix(lower, "keyboard-") {
		layout := strings.ToUpper(strings.TrimPrefix(lower, "keyboard-"))
		return "键盘 - " + layout + " (" + imName + ")", true
	}
	switch lower {
	case "pinyin":
		return "拼音 (Fcitx5 Pinyin)", false
	case "shuangpin":
		return "双拼 (Fcitx5 Shuangpin)", false
	case "rime":
		return "中州韵 (Fcitx5 Rime)", false
	case "wubi", "wubi86", "wubi98":
		return "五笔 (" + imName + ")", false
	case "mozc":
		return "日本語 (Fcitx5 Mozc)", false
	case "hangul":
		return "한국어 (Fcitx5 Hangul)", false
	default:
		return "Fcitx5 - " + imName, false
	}
}

func (a *Adapter) isFcitx5Available() bool {
	if a.hasCommand("fcitx5-remote") {
		return true
	}
	if conn, err := dbus.SessionBus(); err == nil {
		var state int32
		if conn.Object(fcitx5Service, fcitx5Path).Call(fcitx5If+".State", 0).Store(&state) == nil {
			return true
		}
	}
	return false
}

func (a *Adapter) ListInputSources() ([]model.InputSourceInfo, error) {
	var out []model.InputSourceInfo

	// 1. Fcitx5 (standard on Arch Linux / Hyprland / Omarchy CJK setups)
	if a.isFcitx5Available() {
		out = append(out,
			model.InputSourceInfo{ID: "fcitx:en", Name: "英文键盘模式 (Fcitx5 English)", IsASCII: true},
			model.InputSourceInfo{ID: "fcitx:zh", Name: "活动输入法模式 (Fcitx5 中文/IME)", IsASCII: false},
		)
		if cfgDir, err := os.UserConfigDir(); err == nil && cfgDir != "" {
			for _, im := range parseFcitx5ConfiguredIMs(filepath.Join(cfgDir, "fcitx5", "profile")) {
				label, isASCII := friendlyFcitx5IMLabel(im)
				out = append(out, model.InputSourceInfo{
					ID:      "fcitxim:" + im,
					Name:    label,
					IsASCII: isASCII,
				})
			}
		}
	}

	// 2. IBus fallback
	if len(out) == 0 && a.hasCommand("ibus") {
		if rawCur, err := a.runCmd("ibus", nil, "engine"); err == nil {
			curEngine := strings.TrimSpace(string(rawCur))
			out = append(out, model.InputSourceInfo{
				ID:      "ibus:xkb:us::eng",
				Name:    "英文键盘 (IBus US)",
				IsASCII: true,
			})
			if curEngine != "" && curEngine != "xkb:us::eng" {
				out = append(out, model.InputSourceInfo{
					ID:      "ibus:" + curEngine,
					Name:    "IBus - " + curEngine,
					IsASCII: strings.HasPrefix(curEngine, "xkb:us"),
				})
			}
		}
	}

	// 3. Hyprland XKB keyboard layouts (when multiple layouts like "us,ru" are configured in input:kb_layout)
	if a.hypr != nil && a.hypr.Available() {
		if dev, err := a.hypr.Devices(); err == nil && dev != nil {
			for _, kb := range dev.Keyboards {
				if !kb.Main && len(dev.Keyboards) > 1 {
					continue
				}
				layouts := strings.Split(kb.Layout, ",")
				if len(layouts) > 1 || len(out) == 0 {
					for idx, rawLayout := range layouts {
						layout := strings.TrimSpace(rawLayout)
						if layout == "" {
							continue
						}
						isASCII := strings.EqualFold(layout, "us") || strings.EqualFold(layout, "gb")
						out = append(out, model.InputSourceInfo{
							ID:      "hyprxkb:" + strconv.Itoa(idx) + ":" + layout,
							Name:    "XKB 键盘布局 - " + strings.ToUpper(layout),
							IsASCII: isASCII,
						})
					}
				}
				break
			}
		}
	}

	if len(out) == 0 {
		out = append(out, model.InputSourceInfo{
			ID:      "xkb:us",
			Name:    "系统默认英文键盘 (US)",
			IsASCII: true,
		})
	}
	return out, nil
}

func (a *Adapter) CurrentInputSource(_ uintptr) (string, error) {
	// 1. Fcitx5 over session D-Bus (fast, no subprocess)
	if conn, err := dbus.SessionBus(); err == nil {
		obj := conn.Object(fcitx5Service, fcitx5Path)
		var state int32
		if obj.Call(fcitx5If+".State", 0).Store(&state) == nil && state > 0 {
			var curIM string
			_ = obj.Call(fcitx5If+".CurrentInputMethod", 0).Store(&curIM)
			return "fcitxstate:" + strconv.Itoa(int(state)) + ":" + strings.TrimSpace(curIM), nil
		}
	}

	// 2. fcitx5-remote CLI fallback
	if a.hasCommand("fcitx5-remote") {
		if rawState, err := a.runCmd("fcitx5-remote", nil); err == nil {
			st := strings.TrimSpace(string(rawState))
			if st == "1" || st == "2" {
				var curIM string
				if rawIM, imErr := a.runCmd("fcitx5-remote", nil, "-n"); imErr == nil {
					curIM = strings.TrimSpace(string(rawIM))
				}
				return "fcitxstate:" + st + ":" + curIM, nil
			}
		}
	}

	// 3. IBus fallback
	if a.hasCommand("ibus") {
		if rawCur, err := a.runCmd("ibus", nil, "engine"); err == nil {
			if eng := strings.TrimSpace(string(rawCur)); eng != "" {
				return "ibus:" + eng, nil
			}
		}
	}

	// 4. Hyprland XKB layout
	if a.hypr != nil && a.hypr.Available() {
		if dev, err := a.hypr.Devices(); err == nil && dev != nil {
			for _, kb := range dev.Keyboards {
				if kb.Main || len(dev.Keyboards) == 1 {
					layouts := strings.Split(kb.Layout, ",")
					if len(layouts) == 1 && strings.TrimSpace(layouts[0]) != "" {
						return "hyprxkb:0:" + strings.TrimSpace(layouts[0]), nil
					}
					break
				}
			}
		}
	}

	return "", nil
}

func (a *Adapter) SelectInputSource(_ uintptr, sourceID string) error {
	trimmed := strings.TrimSpace(sourceID)
	if trimmed == "" {
		return nil
	}
	lower := strings.ToLower(trimmed)

	// Handle Fcitx5 tokens ("fcitx:en", "fcitx:zh", "fcitxim:<name>", and saved "fcitxstate:<state>:<im>")
	if strings.HasPrefix(lower, "fcitx") {
		var wantActive *bool
		var wantIM string
		tTrue, tFalse := true, false

		switch {
		case lower == "fcitx:en" || lower == "fcitx:inactive":
			wantActive = &tFalse
		case lower == "fcitx:zh" || lower == "fcitx:active":
			wantActive = &tTrue
		case strings.HasPrefix(lower, "fcitxim:"):
			wantIM = strings.TrimSpace(trimmed[len("fcitxim:"):])
		case strings.HasPrefix(lower, "fcitxstate:"):
			parts := strings.SplitN(trimmed[len("fcitxstate:"):], ":", 2)
			if parts[0] == "1" {
				wantActive = &tFalse
			} else if parts[0] == "2" {
				wantActive = &tTrue
				if len(parts) == 2 && !strings.HasPrefix(strings.ToLower(parts[1]), "keyboard-") {
					wantIM = strings.TrimSpace(parts[1])
				}
			}
		}

		if conn, err := dbus.SessionBus(); err == nil {
			obj := conn.Object(fcitx5Service, fcitx5Path)
			if wantIM != "" {
				if obj.Call(fcitx5If+".SetCurrentIM", 0, wantIM).Err == nil {
					return nil
				}
			} else if wantActive != nil {
				method := "Deactivate"
				if *wantActive {
					method = "Activate"
				}
				if obj.Call(fcitx5If+"."+method, 0).Err == nil {
					return nil
				}
			}
		}

		if a.hasCommand("fcitx5-remote") {
			if wantIM != "" {
				_, err := a.runCmd("fcitx5-remote", nil, "-s", wantIM)
				return err
			}
			if wantActive != nil {
				flag := "-c"
				if *wantActive {
					flag = "-o"
				}
				_, err := a.runCmd("fcitx5-remote", nil, flag)
				return err
			}
		}
		return nil
	}

	if strings.HasPrefix(lower, "ibus:") {
		eng := strings.TrimSpace(trimmed[len("ibus:"):])
		if eng != "" && a.hasCommand("ibus") {
			_, err := a.runCmd("ibus", nil, "engine", eng)
			return err
		}
		return nil
	}

	if strings.HasPrefix(lower, "hyprxkb:") && a.hypr != nil && a.hypr.Available() {
		parts := strings.SplitN(trimmed[len("hyprxkb:"):], ":", 2)
		if idx, err := strconv.Atoi(strings.TrimSpace(parts[0])); err == nil && idx >= 0 {
			_, reqErr := a.hypr.Request("switchxkblayout all " + strconv.Itoa(idx))
			return reqErr
		}
	}

	return nil
}
