//go:build linux

package linux

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/godbus/dbus/v5"

	"clipgear/internal/platform"
	"clipgear/pkg/model"
)

const (
	portalDesktopDest         = "org.freedesktop.portal.Desktop"
	portalBackendDestPrefix   = "org.freedesktop.impl.portal.desktop."
	portalGTKBackendDest      = "org.freedesktop.impl.portal.desktop.gtk"
	portalDesktopPath         = dbus.ObjectPath("/org/freedesktop/portal/desktop")
	portalHostRegistryIf      = "org.freedesktop.host.portal.Registry"
	portalGlobalShortcutsIf   = "org.freedesktop.portal.GlobalShortcuts"
	portalRequestIf           = "org.freedesktop.portal.Request"
	portalSessionIf           = "org.freedesktop.portal.Session"
	dbusDaemonDest            = "org.freedesktop.DBus"
	dbusNameOwnerChangedMatch = "NameOwnerChanged"
)

var defaultPortalRetryBackoffs = []time.Duration{
	400 * time.Millisecond,
	800 * time.Millisecond,
	1600 * time.Millisecond,
	3200 * time.Millisecond,
	5 * time.Second,
	8 * time.Second,
}

// portalShortcutBindEntry marshals to D-Bus signature (sa{sv}) inside a(sa{sv}).
type portalShortcutBindEntry struct {
	ID      string
	Options map[string]dbus.Variant
}

type portalResponse struct {
	Code    uint32
	Results map[string]dbus.Variant
}

type portalShortcutsClient struct {
	conn       *dbus.Conn
	appID      string
	version    uint32
	senderSlug string
	onActivate func(portalID string)
	onChanged  func()
	onClosed   func(client *portalShortcutsClient)
	doneCh     chan struct{}

	mu          sync.Mutex
	seq         atomic.Uint64
	sessionPath dbus.ObjectPath
	boundIDs    []string
	triggers    map[string]string
	pendingReqs map[dbus.ObjectPath]chan portalResponse
	earlyResps  map[dbus.ObjectPath]portalResponse
	closing     bool
	closed      bool
}

func newPortalShortcutsClient(
	dbusAddr string,
	appID string,
	onActivate func(portalID string),
	onChanged func(),
	onClosed func(client *portalShortcutsClient),
) (*portalShortcutsClient, error) {
	var (
		conn *dbus.Conn
		err  error
	)
	if strings.TrimSpace(dbusAddr) != "" {
		conn, err = dbus.Connect(strings.TrimSpace(dbusAddr))
	} else {
		conn, err = dbus.ConnectSessionBus()
	}
	if err != nil {
		return nil, err
	}

	if strings.TrimSpace(appID) == "" {
		appID = model.AppBundleID
	}

	obj := conn.Object(portalDesktopDest, portalDesktopPath)

	// Must be the VERY FIRST portal call on this private D-Bus connection so xdg-desktop-portal
	// associates our host process connection with com.sunshow.clipgear (avoiding "Registered too late").
	regCtx, regCancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	_ = obj.CallWithContext(
		regCtx,
		portalHostRegistryIf+".Register",
		0,
		appID,
		map[string]dbus.Variant{},
	).Err
	regCancel()

	verCtx, verCancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	var verVar dbus.Variant
	verErr := obj.CallWithContext(
		verCtx,
		"org.freedesktop.DBus.Properties.Get",
		0,
		portalGlobalShortcutsIf,
		"version",
	).Store(&verVar)
	verCancel()
	if verErr != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("query GlobalShortcuts portal version: %w", verErr)
	}

	version := extractPortalUint32(verVar.Value())
	if version == 0 {
		_ = conn.Close()
		return nil, errors.New("GlobalShortcuts portal version is 0")
	}

	names := conn.Names()
	if len(names) == 0 || strings.TrimSpace(names[0]) == "" {
		_ = conn.Close()
		return nil, errors.New("empty D-Bus connection unique name")
	}
	senderSlug := strings.ReplaceAll(strings.TrimPrefix(strings.TrimSpace(names[0]), ":"), ".", "_")

	c := &portalShortcutsClient{
		conn:        conn,
		appID:       appID,
		version:     version,
		senderSlug:  senderSlug,
		onActivate:  onActivate,
		onChanged:   onChanged,
		onClosed:    onClosed,
		doneCh:      make(chan struct{}),
		triggers:    make(map[string]string),
		pendingReqs: make(map[dbus.ObjectPath]chan portalResponse),
		earlyResps:  make(map[dbus.ObjectPath]portalResponse),
	}

	sigCh := make(chan *dbus.Signal, 64)
	conn.Signal(sigCh)
	_ = conn.AddMatchSignal(
		dbus.WithMatchObjectPath(portalDesktopPath),
		dbus.WithMatchInterface(portalGlobalShortcutsIf),
	)
	_ = conn.AddMatchSignal(
		dbus.WithMatchInterface(portalRequestIf),
		dbus.WithMatchMember("Response"),
	)
	_ = conn.AddMatchSignal(
		dbus.WithMatchInterface(portalSessionIf),
		dbus.WithMatchMember("Closed"),
	)

	go c.signalLoop(sigCh)
	return c, nil
}

func extractPortalUint32(v any) uint32 {
	switch n := v.(type) {
	case uint32:
		return n
	case uint16:
		return uint32(n)
	case uint64:
		return uint32(n)
	case int32:
		if n > 0 {
			return uint32(n)
		}
	case int64:
		if n > 0 {
			return uint32(n)
		}
	case int:
		if n > 0 {
			return uint32(n)
		}
	}
	return 0
}

func extractPortalObjectPath(v any) dbus.ObjectPath {
	switch p := v.(type) {
	case dbus.ObjectPath:
		return p
	case string:
		trimmed := strings.TrimSpace(p)
		if strings.HasPrefix(trimmed, "/") {
			return dbus.ObjectPath(trimmed)
		}
	}
	return ""
}

func (c *portalShortcutsClient) expectedRequestPath(token string) dbus.ObjectPath {
	return dbus.ObjectPath(fmt.Sprintf("/org/freedesktop/portal/desktop/request/%s/%s", c.senderSlug, token))
}

func (c *portalShortcutsClient) expectedSessionPath(token string) dbus.ObjectPath {
	return dbus.ObjectPath(fmt.Sprintf("/org/freedesktop/portal/desktop/session/%s/%s", c.senderSlug, token))
}

func (c *portalShortcutsClient) signalLoop(sigCh <-chan *dbus.Signal) {
	for sig := range sigCh {
		if sig == nil {
			continue
		}
		switch sig.Name {
		case portalRequestIf + ".Response":
			if len(sig.Body) < 2 {
				continue
			}
			code := extractPortalUint32(sig.Body[0])
			results, _ := sig.Body[1].(map[string]dbus.Variant)
			resp := portalResponse{Code: code, Results: results}

			c.mu.Lock()
			ch, ok := c.pendingReqs[sig.Path]
			if ok {
				delete(c.pendingReqs, sig.Path)
			} else {
				if len(c.earlyResps) > 32 {
					clear(c.earlyResps)
				}
				c.earlyResps[sig.Path] = resp
			}
			c.mu.Unlock()

			if ok && ch != nil {
				select {
				case ch <- resp:
				default:
				}
			}

		case portalGlobalShortcutsIf + ".Activated":
			if len(sig.Body) < 2 {
				continue
			}
			sessPath := extractPortalObjectPath(sig.Body[0])
			shortcutID, _ := sig.Body[1].(string)
			shortcutID = strings.TrimSpace(shortcutID)
			if shortcutID == "" {
				continue
			}
			c.mu.Lock()
			activeSess := c.sessionPath
			closed := c.closed
			c.mu.Unlock()
			if closed || (activeSess != "" && sessPath != "" && sessPath != activeSess) {
				continue
			}
			if c.onActivate != nil {
				c.onActivate(shortcutID)
			}

		case portalGlobalShortcutsIf + ".ShortcutsChanged":
			if len(sig.Body) < 2 {
				continue
			}
			sessPath := extractPortalObjectPath(sig.Body[0])
			trigs := parsePortalShortcutTriggers(sig.Body[1])

			c.mu.Lock()
			activeSess := c.sessionPath
			closed := c.closed
			matched := !closed && (activeSess == "" || sessPath == "" || sessPath == activeSess)
			if matched {
				c.triggers = trigs
			}
			c.mu.Unlock()

			if matched && c.onChanged != nil {
				c.onChanged()
			}

		case portalSessionIf + ".Closed":
			c.mu.Lock()
			wasActive := !c.closed && !c.closing && c.sessionPath != "" && sig.Path == c.sessionPath
			if wasActive {
				c.sessionPath = ""
				c.boundIDs = nil
			}
			c.mu.Unlock()

			if wasActive && c.onClosed != nil {
				c.onClosed(c)
			}
		}
	}
}

func (c *portalShortcutsClient) callRequest(
	token string,
	timeout time.Duration,
	invoke func(ctx context.Context) (dbus.ObjectPath, error),
) (portalResponse, error) {
	expectedPath := c.expectedRequestPath(token)
	waitCh := make(chan portalResponse, 1)

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return portalResponse{}, errors.New("portal client closed")
	}
	delete(c.earlyResps, expectedPath)
	c.pendingReqs[expectedPath] = waitCh
	c.mu.Unlock()

	var actualPath dbus.ObjectPath
	cleanupPending := func() {
		c.mu.Lock()
		delete(c.pendingReqs, expectedPath)
		if actualPath != "" {
			delete(c.pendingReqs, actualPath)
		}
		c.mu.Unlock()
	}

	callCtx, cancel := context.WithTimeout(context.Background(), timeout)
	var err error
	actualPath, err = invoke(callCtx)
	cancel()
	if err != nil {
		cleanupPending()
		return portalResponse{}, err
	}

	if actualPath != "" && actualPath != expectedPath {
		c.mu.Lock()
		if early, hadEarly := c.earlyResps[actualPath]; hadEarly {
			delete(c.earlyResps, actualPath)
			delete(c.pendingReqs, expectedPath)
			c.mu.Unlock()
			return early, nil
		}
		c.pendingReqs[actualPath] = waitCh
		c.mu.Unlock()
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case resp := <-waitCh:
		cleanupPending()
		return resp, nil
	case <-c.doneCh:
		cleanupPending()
		return portalResponse{}, errors.New("portal client closed")
	case <-timer.C:
		cleanupPending()
		return portalResponse{}, errors.New("timed out waiting for portal Request.Response")
	}
}

func (c *portalShortcutsClient) closeActiveSession() {
	c.mu.Lock()
	sess := c.sessionPath
	c.sessionPath = ""
	c.boundIDs = nil
	if sess == "" || c.closed {
		c.mu.Unlock()
		return
	}
	c.closing = true
	c.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 1000*time.Millisecond)
	_ = c.conn.Object(portalDesktopDest, sess).CallWithContext(ctx, portalSessionIf+".Close", 0).Err
	cancel()

	c.mu.Lock()
	c.closing = false
	c.mu.Unlock()
}

func (c *portalShortcutsClient) syncShortcuts(specs []platform.PortalShortcutSpec) error {
	wantIDs := make([]string, 0, len(specs))
	for _, s := range specs {
		id := strings.TrimSpace(s.PortalID)
		if id != "" {
			wantIDs = append(wantIDs, id)
		}
	}

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return errors.New("portal client closed")
	}
	if c.sessionPath != "" && slices.Equal(c.boundIDs, wantIDs) {
		c.mu.Unlock()
		return nil
	}
	c.mu.Unlock()

	c.closeActiveSession()
	if len(wantIDs) == 0 {
		return nil
	}

	seq := c.seq.Add(1)
	createReqToken := fmt.Sprintf("cg_create_%d", seq)
	sessToken := fmt.Sprintf("cg_sess_%d", seq)
	obj := c.conn.Object(portalDesktopDest, portalDesktopPath)

	createResp, err := c.callRequest(createReqToken, 4*time.Second, func(ctx context.Context) (dbus.ObjectPath, error) {
		var reqHandle dbus.ObjectPath
		opts := map[string]dbus.Variant{
			"handle_token":         dbus.MakeVariant(createReqToken),
			"session_handle_token": dbus.MakeVariant(sessToken),
		}
		callErr := obj.CallWithContext(ctx, portalGlobalShortcutsIf+".CreateSession", 0, opts).Store(&reqHandle)
		return reqHandle, callErr
	})
	if err != nil {
		return fmt.Errorf("GlobalShortcuts.CreateSession: %w", err)
	}
	if createResp.Code != 0 {
		return fmt.Errorf("GlobalShortcuts.CreateSession rejected with code %d", createResp.Code)
	}

	var sessPath dbus.ObjectPath
	if createResp.Results != nil {
		if v, ok := createResp.Results["session_handle"]; ok {
			sessPath = extractPortalObjectPath(v.Value())
		}
	}
	if sessPath == "" {
		sessPath = c.expectedSessionPath(sessToken)
	}

	entries := make([]portalShortcutBindEntry, 0, len(specs))
	for _, s := range specs {
		id := strings.TrimSpace(s.PortalID)
		if id == "" {
			continue
		}
		desc := strings.TrimSpace(s.Description)
		if desc == "" {
			desc = id
		}
		opts := map[string]dbus.Variant{
			"description": dbus.MakeVariant(desc),
		}
		if trig := canonicalToXDGPreferredTrigger(s.PreferredTrigger); trig != "" {
			opts["preferred_trigger"] = dbus.MakeVariant(trig)
		}
		entries = append(entries, portalShortcutBindEntry{
			ID:      id,
			Options: opts,
		})
	}

	bindReqToken := fmt.Sprintf("cg_bind_%d", seq)
	bindResp, err := c.callRequest(bindReqToken, 4*time.Second, func(ctx context.Context) (dbus.ObjectPath, error) {
		var reqHandle dbus.ObjectPath
		opts := map[string]dbus.Variant{
			"handle_token": dbus.MakeVariant(bindReqToken),
		}
		callErr := obj.CallWithContext(
			ctx,
			portalGlobalShortcutsIf+".BindShortcuts",
			0,
			sessPath,
			entries,
			"",
			opts,
		).Store(&reqHandle)
		return reqHandle, callErr
	})
	if err != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 800*time.Millisecond)
		_ = c.conn.Object(portalDesktopDest, sessPath).CallWithContext(ctx, portalSessionIf+".Close", 0).Err
		cancel()
		return fmt.Errorf("GlobalShortcuts.BindShortcuts: %w", err)
	}
	if bindResp.Code != 0 {
		ctx, cancel := context.WithTimeout(context.Background(), 800*time.Millisecond)
		_ = c.conn.Object(portalDesktopDest, sessPath).CallWithContext(ctx, portalSessionIf+".Close", 0).Err
		cancel()
		return fmt.Errorf("GlobalShortcuts.BindShortcuts rejected with code %d", bindResp.Code)
	}

	var returnedTrigs map[string]string
	if bindResp.Results != nil {
		if scVar, ok := bindResp.Results["shortcuts"]; ok {
			returnedTrigs = parsePortalShortcutTriggers(scVar.Value())
		}
	}
	if returnedTrigs == nil {
		returnedTrigs = make(map[string]string)
	}

	c.mu.Lock()
	c.sessionPath = sessPath
	c.boundIDs = wantIDs
	c.triggers = returnedTrigs
	c.mu.Unlock()
	return nil
}

func (c *portalShortcutsClient) configureShortcuts() error {
	c.mu.Lock()
	closed := c.closed
	ver := c.version
	sess := c.sessionPath
	c.mu.Unlock()

	if closed {
		return errors.New("GlobalShortcuts portal 连接已关闭")
	}
	if ver < 2 {
		return errors.New("当前桌面环境（如 xdg-desktop-portal-hyprland）未实现 ConfigureShortcuts 配置对话框，请在系统设置或合成器配置中绑定")
	}
	if sess == "" {
		return errors.New("GlobalShortcuts 会话尚未就绪")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return c.conn.Object(portalDesktopDest, portalDesktopPath).CallWithContext(
		ctx,
		portalGlobalShortcutsIf+".ConfigureShortcuts",
		0,
		sess,
		"",
		map[string]dbus.Variant{},
	).Err
}

func (c *portalShortcutsClient) snapshotTriggers() (version uint32, hasSession bool, triggers map[string]string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make(map[string]string, len(c.triggers))
	for k, v := range c.triggers {
		out[k] = v
	}
	return c.version, c.sessionPath != "", out
}

func (c *portalShortcutsClient) hasActiveSession() bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return !c.closed && c.sessionPath != ""
}

// Abort tears down the D-Bus connection immediately without invoking remote Session.Close,
// used when xdg-desktop-portal or its backend has exited/restarted so we do not block on or
// auto-activate a dying bus name.
func (c *portalShortcutsClient) Abort() {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	c.sessionPath = ""
	c.boundIDs = nil
	close(c.doneCh)
	conn := c.conn
	c.mu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
}

func (c *portalShortcutsClient) Close() {
	if c == nil {
		return
	}
	c.closeActiveSession()
	c.Abort()
}

func parsePortalShortcutTriggers(raw any) map[string]string {
	out := make(map[string]string)
	if v, ok := raw.(dbus.Variant); ok {
		raw = v.Value()
	}

	extractPair := func(id string, props map[string]dbus.Variant) {
		cleanID := strings.TrimSpace(id)
		if cleanID == "" || props == nil {
			return
		}
		if tv, ok := props["trigger_description"]; ok {
			if s, ok := tv.Value().(string); ok && strings.TrimSpace(s) != "" {
				out[cleanID] = strings.TrimSpace(s)
			}
		}
	}

	switch arr := raw.(type) {
	case []portalShortcutBindEntry:
		for _, item := range arr {
			extractPair(item.ID, item.Options)
		}
	case [][]any:
		for _, row := range arr {
			if len(row) >= 2 {
				id, _ := row[0].(string)
				props, _ := row[1].(map[string]dbus.Variant)
				extractPair(id, props)
			}
		}
	case []any:
		for _, elem := range arr {
			switch item := elem.(type) {
			case []any:
				if len(item) >= 2 {
					id, _ := item[0].(string)
					props, _ := item[1].(map[string]dbus.Variant)
					extractPair(id, props)
				}
			case portalShortcutBindEntry:
				extractPair(item.ID, item.Options)
			}
		}
	}
	return out
}

// canonicalToXDGPreferredTrigger converts a canonical ClipGear shortcut (e.g. "Alt+Shift+V")
// to the Freedesktop XDG shortcuts-spec trigger string (e.g. "ALT+SHIFT+v").
func canonicalToXDGPreferredTrigger(shortcut string) string {
	trimmed := strings.TrimSpace(shortcut)
	if trimmed == "" {
		return ""
	}
	parts := strings.Split(trimmed, "+")
	var hasCtrl, hasAlt, hasShift, hasLogo bool
	for i := 0; i < len(parts)-1; i++ {
		switch strings.ToLower(strings.TrimSpace(parts[i])) {
		case "ctrl", "control", "cmdorctrl":
			hasCtrl = true
		case "alt", "option", "optionoralt":
			hasAlt = true
		case "shift":
			hasShift = true
		case "super", "cmd", "command", "win", "logo":
			hasLogo = true
		default:
			return ""
		}
	}
	xkbKey := mapKeyToHyprlandXKB(parts[len(parts)-1])
	if xkbKey == "" {
		return ""
	}
	var tokens []string
	if hasCtrl {
		tokens = append(tokens, "CTRL")
	}
	if hasAlt {
		tokens = append(tokens, "ALT")
	}
	if hasShift {
		tokens = append(tokens, "SHIFT")
	}
	if hasLogo {
		tokens = append(tokens, "LOGO")
	}
	tokens = append(tokens, xkbKey)
	return strings.Join(tokens, "+")
}

func formatHyprBindTrigger(modmask uint32, rawKey string) string {
	key := strings.TrimSpace(rawKey)
	if key == "" {
		return ""
	}
	var tokens []string
	if (modmask & hyprModCtrl) != 0 {
		tokens = append(tokens, "Ctrl")
	}
	if (modmask & hyprModAlt) != 0 {
		tokens = append(tokens, "Alt")
	}
	if (modmask & hyprModShift) != 0 {
		tokens = append(tokens, "Shift")
	}
	if (modmask & hyprModSuper) != 0 {
		tokens = append(tokens, "Super")
	}

	var dispKey string
	switch strings.ToLower(key) {
	case "return", "enter", "kp_enter":
		dispKey = "Enter"
	case "space":
		dispKey = "Space"
	case "tab":
		dispKey = "Tab"
	case "backspace":
		dispKey = "Backspace"
	case "delete":
		dispKey = "Del"
	case "escape":
		dispKey = "Esc"
	case "up":
		dispKey = "↑"
	case "down":
		dispKey = "↓"
	case "left":
		dispKey = "←"
	case "right":
		dispKey = "→"
	case "prior", "page_up":
		dispKey = "PageUp"
	case "next", "page_down":
		dispKey = "PageDown"
	case "bracketleft":
		dispKey = "["
	case "bracketright":
		dispKey = "]"
	case "backslash":
		dispKey = `\`
	case "semicolon":
		dispKey = ";"
	case "apostrophe":
		dispKey = "'"
	case "comma":
		dispKey = ","
	case "period":
		dispKey = "."
	case "slash":
		dispKey = "/"
	case "minus":
		dispKey = "-"
	case "equal":
		dispKey = "="
	case "grave":
		dispKey = "`"
	default:
		if len(key) == 1 {
			dispKey = strings.ToUpper(key)
		} else if len(key) <= 3 && (key[0] == 'f' || key[0] == 'F') {
			dispKey = strings.ToUpper(key)
		} else {
			dispKey = key
		}
	}
	tokens = append(tokens, dispKey)
	return strings.Join(tokens, "+")
}

func (a *Adapter) queryHyprlandGlobalShortcutTriggers(appID string) map[string]string {
	if a.hypr == nil || !a.hypr.Available() {
		return nil
	}
	binds, err := a.hypr.Binds()
	if err != nil || len(binds) == 0 {
		return nil
	}
	if strings.TrimSpace(appID) == "" {
		appID = model.AppBundleID
	}
	prefix := appID + ":"

	grouped := make(map[string][]string)
	for _, b := range binds {
		if b.Submap != "" || !strings.EqualFold(strings.TrimSpace(b.Dispatcher), "global") {
			continue
		}
		arg := strings.TrimSpace(b.Arg)
		var id string
		switch {
		case strings.HasPrefix(arg, prefix):
			id = strings.TrimSpace(strings.TrimPrefix(arg, prefix))
		case strings.HasPrefix(arg, ":"):
			id = strings.TrimSpace(strings.TrimPrefix(arg, ":"))
		default:
			continue
		}
		if id == "" {
			continue
		}
		trig := formatHyprBindTrigger(b.Modmask, b.Key)
		if trig == "" {
			continue
		}
		if !slices.Contains(grouped[id], trig) {
			grouped[id] = append(grouped[id], trig)
		}
	}

	// Hyprland 0.57+ Lua config mode reports `HL.Dispatcher(global)` with an opaque Lua registry ID in `j/binds`.
	// Scan active `.lua` files in `~/.config/hypr` (read-only) for `bind(..., hl.dsp.global("appID:id"))` so live bindings appear in Settings.
	if cfgDir := a.resolveHyprlandConfigDir(); cfgDir != "" {
		for id, trigs := range scanHyprlandLuaGlobalShortcutBinds(cfgDir, appID) {
			for _, trig := range trigs {
				if !slices.Contains(grouped[id], trig) {
					grouped[id] = append(grouped[id], trig)
				}
			}
		}
	}

	out := make(map[string]string, len(grouped))
	for id, list := range grouped {
		out[id] = strings.Join(list, " / ")
	}
	return out
}

func (a *Adapter) resolveHyprlandConfigDir() string {
	if a.hyprConfigDir != "" {
		return a.hyprConfigDir
	}
	if a.hasHyprSocketOverride {
		return ""
	}
	cfgRoot, err := os.UserConfigDir()
	if err != nil || cfgRoot == "" {
		return ""
	}
	return filepath.Join(cfgRoot, "hypr")
}

func isLuaIdentChar(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_'
}

func readLuaQuotedLiteral(src string, quotePos int) (val string, nextPos int, ok bool) {
	if quotePos < 0 || quotePos >= len(src) {
		return "", quotePos, false
	}
	quote := src[quotePos]
	if quote != '"' && quote != '\'' {
		return "", quotePos, false
	}
	var b strings.Builder
	i := quotePos + 1
	for i < len(src) {
		c := src[i]
		i++
		if c == '\\' && i < len(src) {
			esc := src[i]
			i++
			b.WriteByte(esc)
			continue
		}
		if c == quote {
			return b.String(), i, true
		}
		if c == '\n' || c == '\r' {
			return "", i, false
		}
		b.WriteByte(c)
	}
	return "", i, false
}

// extractHyprLuaGlobalBinds finds balanced `bind(...)` / `hl.bind(...)` calls in comment-stripped Lua source
// so neighboring `bind("SUPER + Q", hl.dsp.exec_cmd(...))` calls never bleed into subsequent `hl.dsp.global(...)` binds.
func extractHyprLuaGlobalBinds(cleaned string) [][2]string {
	var pairs [][2]string
	n := len(cleaned)
	for i := 0; i < n; {
		c := cleaned[i]
		if c == '"' || c == '\'' {
			_, next, _ := readLuaQuotedLiteral(cleaned, i)
			if next <= i {
				i++
			} else {
				i = next
			}
			continue
		}
		if i+4 <= n && cleaned[i:i+4] == "bind" &&
			(i == 0 || !isLuaIdentChar(cleaned[i-1])) &&
			(i+4 == n || !isLuaIdentChar(cleaned[i+4])) {
			j := i + 4
			for j < n && (cleaned[j] == ' ' || cleaned[j] == '\t' || cleaned[j] == '\r' || cleaned[j] == '\n') {
				j++
			}
			if j < n && cleaned[j] == '(' {
				openPos := j
				depth := 1
				k := openPos + 1
				for k < n && depth > 0 {
					ch := cleaned[k]
					if ch == '"' || ch == '\'' {
						_, next, _ := readLuaQuotedLiteral(cleaned, k)
						if next <= k {
							k++
						} else {
							k = next
						}
						continue
					}
					switch ch {
					case '(':
						depth++
					case ')':
						depth--
					}
					k++
				}
				if depth == 0 {
					callBody := cleaned[openPos+1 : k-1]
					if trigRaw, targetFull, ok := parseSingleLuaBindCall(callBody); ok {
						pairs = append(pairs, [2]string{trigRaw, targetFull})
					}
					i = k
					continue
				}
			}
		}
		i++
	}
	return pairs
}

func parseSingleLuaBindCall(callBody string) (trigRaw, targetFull string, ok bool) {
	n := len(callBody)
	p := 0
	for p < n && (callBody[p] == ' ' || callBody[p] == '\t' || callBody[p] == '\r' || callBody[p] == '\n') {
		p++
	}
	if p >= n || (callBody[p] != '"' && callBody[p] != '\'') {
		return "", "", false
	}
	trig, afterTrig, ok := readLuaQuotedLiteral(callBody, p)
	if !ok || strings.TrimSpace(trig) == "" {
		return "", "", false
	}
	rest := callBody[afterTrig:]
	idx := strings.Index(rest, "hl.dsp.global")
	if idx < 0 {
		return "", "", false
	}
	q := idx + len("hl.dsp.global")
	for q < len(rest) && (rest[q] == ' ' || rest[q] == '\t' || rest[q] == '\r' || rest[q] == '\n') {
		q++
	}
	if q >= len(rest) || rest[q] != '(' {
		return "", "", false
	}
	q++
	for q < len(rest) && (rest[q] == ' ' || rest[q] == '\t' || rest[q] == '\r' || rest[q] == '\n') {
		q++
	}
	target, _, ok := readLuaQuotedLiteral(rest, q)
	if !ok || strings.TrimSpace(target) == "" {
		return "", "", false
	}
	return trig, target, true
}

func stripLuaComments(src string) string {
	var b strings.Builder
	b.Grow(len(src))
	n := len(src)
	for i := 0; i < n; {
		ch := src[i]
		if ch == '"' || ch == '\'' {
			quote := ch
			b.WriteByte(ch)
			i++
			for i < n {
				c := src[i]
				b.WriteByte(c)
				i++
				if c == '\\' && i < n {
					b.WriteByte(src[i])
					i++
					continue
				}
				if c == quote {
					break
				}
			}
			continue
		}
		if ch == '-' && i+1 < n && src[i+1] == '-' {
			if i+3 < n && src[i+2] == '[' && src[i+3] == '[' {
				end := strings.Index(src[i+4:], "]]")
				if end < 0 {
					break
				}
				i += 4 + end + 2
				b.WriteByte(' ')
				continue
			}
			nl := strings.IndexByte(src[i+2:], '\n')
			if nl < 0 {
				break
			}
			i += 2 + nl
			continue
		}
		b.WriteByte(ch)
		i++
	}
	return b.String()
}

func formatHyprLuaTrigger(raw string) string {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == '+' || r == ',' || r == ' ' || r == '\t'
	})
	if len(parts) == 0 {
		return ""
	}
	var modmask uint32
	var keyTok string
	for _, p := range parts {
		switch strings.ToUpper(strings.TrimSpace(p)) {
		case "":
			continue
		case "CTRL", "CONTROL", "CTRL_L", "CTRL_R", "CONTROL_L", "CONTROL_R":
			modmask |= hyprModCtrl
		case "ALT", "MOD1", "ALT_L", "ALT_R":
			modmask |= hyprModAlt
		case "SHIFT", "SHIFT_L", "SHIFT_R":
			modmask |= hyprModShift
		case "SUPER", "WIN", "LOGO", "MOD4", "SUPER_L", "SUPER_R":
			modmask |= hyprModSuper
		default:
			keyTok = p
		}
	}
	if keyTok == "" {
		return ""
	}
	return formatHyprBindTrigger(modmask, keyTok)
}

func scanHyprlandLuaGlobalShortcutBinds(rootDir, appID string) map[string][]string {
	resolvedRoot := rootDir
	if eval, err := filepath.EvalSymlinks(rootDir); err == nil && eval != "" {
		resolvedRoot = eval
	}
	st, err := os.Stat(resolvedRoot)
	if err != nil || !st.IsDir() {
		return nil
	}

	prefix := appID + ":"
	out := make(map[string][]string)
	filesRead := 0

	_ = filepath.WalkDir(resolvedRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".") && path != resolvedRoot {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(strings.ToLower(d.Name()), ".lua") {
			return nil
		}
		if filesRead >= 64 {
			return filepath.SkipAll
		}
		info, iErr := os.Stat(path)
		if iErr != nil || info.IsDir() || info.Size() > 256*1024 {
			return nil
		}
		raw, rErr := os.ReadFile(path)
		if rErr != nil {
			return nil
		}
		filesRead++

		cleaned := stripLuaComments(string(raw))
		for _, pair := range extractHyprLuaGlobalBinds(cleaned) {
			fullTarget := strings.TrimSpace(pair[1])
			var id string
			switch {
			case strings.HasPrefix(fullTarget, prefix):
				id = strings.TrimSpace(strings.TrimPrefix(fullTarget, prefix))
			case strings.HasPrefix(fullTarget, ":"):
				id = strings.TrimSpace(strings.TrimPrefix(fullTarget, ":"))
			default:
				continue
			}
			if id == "" {
				continue
			}
			trig := formatHyprLuaTrigger(pair[0])
			if trig != "" && !slices.Contains(out[id], trig) {
				out[id] = append(out[id], trig)
			}
		}
		return nil
	})
	return out
}

func normalizeIPCActionAliases(portalID string) []string {
	id := strings.TrimSpace(portalID)
	switch id {
	case "toggle_popup":
		return []string{"toggle_popup", "toggle", "global"}
	case "quick_phrases":
		return []string{"quick_phrases", "phrases", "toggle-phrases"}
	case "scratchpad":
		return []string{"scratchpad", "toggle-scratchpad"}
	case "screenshot":
		return []string{"screenshot"}
	case "color_picker":
		return []string{"color_picker", "colorpicker", "color-picker"}
	case "keep_awake":
		return []string{"keep_awake", "keepawake", "keep-awake", "toggle-keep-awake"}
	case "win_minimize_all":
		return []string{"win_minimize_all", "win:minimize_all_toggle", "win_minimize_all_toggle"}
	default:
		if strings.HasPrefix(id, "win_") {
			act := strings.TrimPrefix(id, "win_")
			return []string{id, "win:" + act}
		}
		return []string{id}
	}
}

type portalBusWatcher struct {
	conn *dbus.Conn
}

func (w *portalBusWatcher) Close() {
	if w != nil && w.conn != nil {
		_ = w.conn.Close()
	}
}

func isRelevantPortalBusName(busName string) bool {
	name := strings.TrimSpace(busName)
	if name == portalDesktopDest {
		return true
	}
	return strings.HasPrefix(name, portalBackendDestPrefix) && name != portalGTKBackendDest
}

func hasNonEmptyPortalSpecs(specs []platform.PortalShortcutSpec) bool {
	for _, s := range specs {
		if strings.TrimSpace(s.PortalID) != "" {
			return true
		}
	}
	return false
}

func (a *Adapter) UsesPortalGlobalShortcuts() bool {
	if a.disablePortalShortcuts {
		return false
	}
	return a.isWaylandSession()
}

func (a *Adapter) SetOnPortalShortcutsChanged(fn func()) {
	a.shortcutMu.Lock()
	a.onPortalChanged = fn
	a.shortcutMu.Unlock()
}

func (a *Adapter) notifyPortalChanged() {
	a.shortcutMu.Lock()
	cb := a.onPortalChanged
	a.shortcutMu.Unlock()
	if cb != nil {
		cb()
	}
}

func (a *Adapter) retryBackoffs() []time.Duration {
	if len(a.portalRetryBackoffs) > 0 {
		return slices.Clone(a.portalRetryBackoffs)
	}
	return slices.Clone(defaultPortalRetryBackoffs)
}

func (a *Adapter) reconnectDelays(initial time.Duration) []time.Duration {
	backoffs := a.retryBackoffs()
	if initial <= 0 {
		return backoffs
	}
	if len(backoffs) > 0 && backoffs[0] < initial {
		initial = backoffs[0]
	}
	out := make([]time.Duration, 0, 1+len(backoffs))
	out = append(out, initial)
	out = append(out, backoffs...)
	return out
}

func (a *Adapter) ensurePortalWatcherLocked() {
	a.shortcutMu.Lock()
	alreadyRunning := a.closed || !a.UsesPortalGlobalShortcuts() || a.portalWatcher != nil
	dbusAddr := a.dbusSessionAddr
	a.shortcutMu.Unlock()
	if alreadyRunning {
		return
	}

	var (
		conn *dbus.Conn
		err  error
	)
	if strings.TrimSpace(dbusAddr) != "" {
		conn, err = dbus.Connect(strings.TrimSpace(dbusAddr))
	} else {
		conn, err = dbus.ConnectSessionBus()
	}
	if err != nil {
		return
	}

	sigCh := make(chan *dbus.Signal, 32)
	conn.Signal(sigCh)
	_ = conn.AddMatchSignal(
		dbus.WithMatchSender(dbusDaemonDest),
		dbus.WithMatchInterface(dbusDaemonDest),
		dbus.WithMatchMember(dbusNameOwnerChangedMatch),
	)

	watcher := &portalBusWatcher{conn: conn}
	a.shortcutMu.Lock()
	if a.closed || a.portalWatcher != nil {
		a.shortcutMu.Unlock()
		watcher.Close()
		return
	}
	a.portalWatcher = watcher
	stopCh := a.portalStopCh
	a.shortcutMu.Unlock()

	go func() {
		for {
			select {
			case <-stopCh:
				return
			case sig, ok := <-sigCh:
				if !ok {
					a.shortcutMu.Lock()
					if a.portalWatcher == watcher {
						a.portalWatcher = nil
					}
					a.shortcutMu.Unlock()
					return
				}
				if sig == nil || sig.Name != dbusDaemonDest+"."+dbusNameOwnerChangedMatch || len(sig.Body) < 3 {
					continue
				}
				busName, _ := sig.Body[0].(string)
				oldOwner, _ := sig.Body[1].(string)
				newOwner, _ := sig.Body[2].(string)
				if !isRelevantPortalBusName(busName) {
					continue
				}
				a.handlePortalBusOwnerChanged(strings.TrimSpace(oldOwner), strings.TrimSpace(newOwner))
			}
		}
	}()
}

func (a *Adapter) handlePortalBusOwnerChanged(oldOwner, newOwner string) {
	if oldOwner != "" {
		// Previous xdg-desktop-portal or backend process exited/restarted: discard stale connection
		// so the next sync creates a fresh private D-Bus connection and re-runs host Registry.Register.
		a.dropPortalClient(true)
	}
	if newOwner != "" {
		a.schedulePortalRetries(a.reconnectDelays(60 * time.Millisecond))
	}
}

func (a *Adapter) dropPortalClient(abort bool) {
	a.shortcutMu.Lock()
	client := a.portalClient
	a.portalClient = nil
	a.shortcutMu.Unlock()
	if client != nil {
		if abort {
			client.Abort()
		} else {
			client.Close()
		}
	}
}

func (a *Adapter) dropSpecificPortalClient(target *portalShortcutsClient, abort bool) {
	if target == nil {
		return
	}
	a.shortcutMu.Lock()
	matched := a.portalClient == target
	if matched {
		a.portalClient = nil
	}
	a.shortcutMu.Unlock()
	if abort {
		target.Abort()
	} else {
		target.Close()
	}
}

func (a *Adapter) newAdapterPortalClient() (*portalShortcutsClient, error) {
	return newPortalShortcutsClient(
		a.dbusSessionAddr,
		model.AppBundleID,
		func(portalID string) {
			a.DispatchShortcutAction(portalID)
		},
		func() {
			a.notifyPortalChanged()
		},
		func(closedClient *portalShortcutsClient) {
			// Automatically recover with a fresh registered D-Bus connection if the session closes.
			a.dropSpecificPortalClient(closedClient, true)
			a.schedulePortalRetries(a.reconnectDelays(150 * time.Millisecond))
		},
	)
}

func (a *Adapter) performPortalSync() (*portalShortcutsClient, bool, error) {
	a.portalSyncMu.Lock()
	defer a.portalSyncMu.Unlock()

	a.ensurePortalWatcherLocked()

	a.shortcutMu.Lock()
	if a.closed || !a.UsesPortalGlobalShortcuts() {
		a.shortcutMu.Unlock()
		return nil, false, nil
	}
	specs := slices.Clone(a.portalSpecs)
	client := a.portalClient
	a.shortcutMu.Unlock()

	if client == nil {
		created, err := a.newAdapterPortalClient()
		if err != nil {
			return nil, false, err
		}
		a.shortcutMu.Lock()
		if a.closed {
			a.shortcutMu.Unlock()
			created.Abort()
			return nil, false, errors.New("portal adapter closed")
		}
		a.portalClient = created
		specs = slices.Clone(a.portalSpecs)
		client = created
		a.shortcutMu.Unlock()
	}

	hadSession := client.hasActiveSession()
	if err := client.syncShortcuts(specs); err != nil {
		if !client.hasActiveSession() {
			a.dropSpecificPortalClient(client, true)
		}
		return nil, false, err
	}
	established := !hadSession && client.hasActiveSession()
	return client, established, nil
}

func (a *Adapter) cancelPortalRetry() {
	a.shortcutMu.Lock()
	a.portalRetryGen++
	a.shortcutMu.Unlock()
}

func (a *Adapter) shouldContinuePortalRetry(gen uint64) bool {
	a.shortcutMu.Lock()
	defer a.shortcutMu.Unlock()
	return !a.closed && a.UsesPortalGlobalShortcuts() && a.portalRetryGen == gen && hasNonEmptyPortalSpecs(a.portalSpecs)
}

func (a *Adapter) waitPortalRetryDelay(d time.Duration, gen uint64) bool {
	if !a.shouldContinuePortalRetry(gen) {
		return false
	}
	if d <= 0 {
		return true
	}
	a.shortcutMu.Lock()
	stopCh := a.portalStopCh
	a.shortcutMu.Unlock()

	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-stopCh:
		return false
	case <-timer.C:
		return a.shouldContinuePortalRetry(gen)
	}
}

func (a *Adapter) schedulePortalRetries(delays []time.Duration) {
	if len(delays) == 0 {
		return
	}
	a.shortcutMu.Lock()
	if a.closed || !a.UsesPortalGlobalShortcuts() || !hasNonEmptyPortalSpecs(a.portalSpecs) {
		a.shortcutMu.Unlock()
		return
	}
	a.portalRetryGen++
	gen := a.portalRetryGen
	a.shortcutMu.Unlock()

	go func() {
		for _, d := range delays {
			if !a.waitPortalRetryDelay(d, gen) {
				return
			}
			_, established, err := a.performPortalSync()
			if err == nil {
				if established {
					a.notifyPortalChanged()
				}
				return
			}
		}
	}()
}

func (a *Adapter) SyncPortalGlobalShortcuts(specs []platform.PortalShortcutSpec) error {
	a.shortcutMu.Lock()
	a.portalSpecs = slices.Clone(specs)
	a.ipcCallbacks = make(map[string]func(), len(specs)*2)
	for _, s := range specs {
		if s.Callback == nil {
			continue
		}
		for _, alias := range normalizeIPCActionAliases(s.PortalID) {
			a.ipcCallbacks[alias] = s.Callback
		}
	}
	canUse := a.UsesPortalGlobalShortcuts() && !a.closed
	a.shortcutMu.Unlock()
	if !canUse {
		return nil
	}

	_, _, err := a.performPortalSync()
	if err != nil {
		if hasNonEmptyPortalSpecs(specs) {
			a.schedulePortalRetries(a.retryBackoffs())
		}
		return err
	}
	a.cancelPortalRetry()
	return nil
}

func (a *Adapter) GetGlobalShortcutsPortalStatus() model.GlobalShortcutsPortalStatus {
	if !a.UsesPortalGlobalShortcuts() {
		return model.GlobalShortcutsPortalStatus{ManagedByPortal: false}
	}

	client, _, _ := a.performPortalSync()

	a.shortcutMu.Lock()
	specs := slices.Clone(a.portalSpecs)
	a.shortcutMu.Unlock()

	var (
		portalVer      uint32
		portalTriggers map[string]string
	)
	if client != nil {
		portalVer, _, portalTriggers = client.snapshotTriggers()
	}

	appID := model.AppBundleID
	isHypr := a.hypr != nil && a.hypr.Available()
	hyprTriggers := a.queryHyprlandGlobalShortcutTriggers(appID)

	items := make([]model.GlobalShortcutBindingInfo, 0, len(specs))
	for _, s := range specs {
		id := strings.TrimSpace(s.PortalID)
		if id == "" {
			continue
		}
		trig := ""
		if portalTriggers != nil {
			trig = strings.TrimSpace(portalTriggers[id])
		}
		if trig == "" && hyprTriggers != nil {
			trig = strings.TrimSpace(hyprTriggers[id])
		}
		items = append(items, model.GlobalShortcutBindingInfo{
			ID:                 id,
			FullID:             appID + ":" + id,
			Description:        strings.TrimSpace(s.Description),
			TriggerDescription: trig,
		})
	}

	return model.GlobalShortcutsPortalStatus{
		ManagedByPortal:       true,
		AppID:                 appID,
		PortalVersion:         portalVer,
		CanConfigureShortcuts: portalVer >= 2,
		IsHyprland:            isHypr,
		Shortcuts:             items,
	}
}

func (a *Adapter) ConfigurePortalGlobalShortcuts() error {
	if !a.UsesPortalGlobalShortcuts() {
		return errors.New("当前桌面会话未使用 XDG GlobalShortcuts Portal")
	}
	client, _, err := a.performPortalSync()
	if err != nil {
		return err
	}
	if client == nil {
		return errors.New("GlobalShortcuts portal 连接已关闭")
	}
	return client.configureShortcuts()
}

func (a *Adapter) DispatchShortcutAction(actionID string) bool {
	key := strings.TrimSpace(actionID)
	if key == "" {
		return false
	}
	a.shortcutMu.Lock()
	cb := a.ipcCallbacks[key]
	a.shortcutMu.Unlock()
	if cb == nil {
		return false
	}
	go cb()
	return true
}

func (a *Adapter) closePortalShortcuts() {
	a.shortcutMu.Lock()
	if a.closed {
		a.shortcutMu.Unlock()
		return
	}
	a.closed = true
	a.portalRetryGen++
	close(a.portalStopCh)
	client := a.portalClient
	a.portalClient = nil
	watcher := a.portalWatcher
	a.portalWatcher = nil
	a.ipcCallbacks = make(map[string]func())
	a.shortcutMu.Unlock()

	if watcher != nil {
		watcher.Close()
	}
	if client != nil {
		client.Close()
	}
}
