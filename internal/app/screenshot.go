package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"math"
	"net/http"
	"strconv"
	"strings"
	stdsync "sync"
	"sync/atomic"

	"clipgear/internal/capture"
	"clipgear/internal/config"
	"clipgear/internal/history"
	"clipgear/internal/platform"
	"clipgear/pkg/model"
)

var (
	errScreenshotDisabled   = errors.New("截图功能未启用，请先在偏好设置中开启")
	errNoScreenshotSession  = errors.New("当前没有进行中的截图会话")
	errScreenshotNotAllowed = errors.New("当前平台不支持屏幕截图")
)

type cachedWindowLayer struct {
	img      *image.NRGBA
	pngBytes []byte
}

type screenshotSession struct {
	id          string
	kind        string
	display     *platform.CapturedDisplay
	displayPNG  []byte
	winRectByID map[uint64]model.ScreenshotWindowRect
	winLayers   map[uint64]*cachedWindowLayer
}

type ScreenshotManager struct {
	cfgMgr    config.Manager
	capturer  platform.ScreenCapturer
	clipboard platform.ClipboardProvider
	svc       history.Service

	mu            stdsync.Mutex
	active        *screenshotSession
	permResetDone atomic.Bool
}

type screenCaptureResetter interface {
	ResetScreenCapturePermission() error
}

func NewScreenshotManager(
	cfgMgr config.Manager,
	capturer platform.ScreenCapturer,
	clipboard platform.ClipboardProvider,
	svc history.Service,
) *ScreenshotManager {
	return &ScreenshotManager{
		cfgMgr:    cfgMgr,
		capturer:  capturer,
		clipboard: clipboard,
		svc:       svc,
	}
}

func encodeFastPNG(img image.Image) ([]byte, error) {
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func encodeStandardPNG(img image.Image) ([]byte, error) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func cropNRGBA(src *image.NRGBA, rect image.Rectangle) (*image.NRGBA, error) {
	if src == nil {
		return nil, errors.New("nil source image")
	}
	clamped := rect.Intersect(src.Bounds())
	w := clamped.Dx()
	h := clamped.Dy()
	if w <= 0 || h <= 0 {
		return nil, errors.New("选区尺寸无效")
	}
	if clamped == src.Bounds() && src.Rect.Min.X == 0 && src.Rect.Min.Y == 0 {
		return src, nil
	}
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		srcOff := src.PixOffset(clamped.Min.X, clamped.Min.Y+y)
		dstOff := y * dst.Stride
		copy(dst.Pix[dstOff:dstOff+w*4], src.Pix[srcOff:srcOff+w*4])
	}
	return dst, nil
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

func (m *ScreenshotManager) IsTrusted() bool {
	if m == nil || m.capturer == nil {
		return false
	}
	return m.capturer.IsScreenCaptureTrusted()
}

func (m *ScreenshotManager) RequestPermission() bool {
	if m == nil || m.capturer == nil {
		return false
	}
	if m.capturer.IsScreenCaptureTrusted() {
		return true
	}
	// macOS 屏幕录制授权勾选后需重启进程 CGPreflightScreenCaptureAccess 才会变为 true；
	// 同一进程生命周期内仅在首次请求授权时执行一次 TCC 重置以清理旧证书残留 csreq，
	// 避免用户勾选授权后、重启前再次触发请求时误清刚刚授予的权限。
	if resetter, ok := m.capturer.(screenCaptureResetter); ok {
		if m.permResetDone.CompareAndSwap(false, true) {
			_ = resetter.ResetScreenCapturePermission()
		}
	}
	if m.capturer.RequestScreenCapturePermission() {
		return true
	}
	_ = m.capturer.OpenScreenCaptureSettings()
	return false
}

func (m *ScreenshotManager) StartSession() (*model.ScreenshotSessionInfo, *platform.CapturedDisplay, error) {
	if m == nil || m.capturer == nil {
		return nil, nil, errScreenshotNotAllowed
	}
	if m.cfgMgr != nil && !m.cfgMgr.Get().ScreenshotEnabled {
		return nil, nil, errScreenshotDisabled
	}

	disp, err := m.capturer.CaptureActiveDisplay()
	if err != nil {
		return nil, nil, err
	}
	if disp == nil || disp.Image == nil {
		return nil, nil, errors.New("抓取屏幕图像为空")
	}

	dispPNG, err := encodeFastPNG(disp.Image)
	if err != nil {
		return nil, nil, fmt.Errorf("编码屏幕预览图失败: %w", err)
	}

	sid, err := model.NewID()
	if err != nil {
		return nil, nil, err
	}

	winMap := make(map[uint64]model.ScreenshotWindowRect, len(disp.Windows))
	winsCopy := make([]model.ScreenshotWindowRect, len(disp.Windows))
	for i, w := range disp.Windows {
		winMap[w.ID] = w
		winsCopy[i] = w
	}

	sess := &screenshotSession{
		id:          sid,
		kind:        "screenshot",
		display:     disp,
		displayPNG:  dispPNG,
		winRectByID: winMap,
		winLayers:   make(map[uint64]*cachedWindowLayer),
	}

	m.mu.Lock()
	m.active = sess
	m.mu.Unlock()

	return m.buildSessionInfo(sess, winsCopy), disp, nil
}

func (m *ScreenshotManager) buildSessionInfo(sess *screenshotSession, wins []model.ScreenshotWindowRect) *model.ScreenshotSessionInfo {
	if sess == nil || sess.display == nil || sess.display.Image == nil {
		return nil
	}
	scale := sess.display.ScaleFactor
	if scale <= 0 {
		scale = 1.0
	}
	if wins == nil {
		wins = make([]model.ScreenshotWindowRect, len(sess.display.Windows))
		copy(wins, sess.display.Windows)
	}
	return &model.ScreenshotSessionInfo{
		SessionID:   sess.id,
		DisplayURL:  fmt.Sprintf("/local-assets/screenshot/%s/display.png", sess.id),
		PixelWidth:  sess.display.Image.Bounds().Dx(),
		PixelHeight: sess.display.Image.Bounds().Dy(),
		ScaleFactor: scale,
		Windows:     wins,
	}
}

func (m *ScreenshotManager) GetActiveSession() *model.ScreenshotSessionInfo {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.active == nil || (m.active.kind != "" && m.active.kind != "screenshot") {
		return nil
	}
	return m.buildSessionInfo(m.active, nil)
}

func (m *ScreenshotManager) CancelSession(sessionID string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.active == nil || (m.active.kind != "" && m.active.kind != "screenshot") {
		return
	}
	if sessionID == "" || m.active.id == sessionID {
		m.active = nil
	}
}

func (m *ScreenshotManager) PrepareWindowLayer(sessionID string, windowID uint64) (*model.ScreenshotWindowLayerInfo, error) {
	if m == nil || m.capturer == nil {
		return nil, errScreenshotNotAllowed
	}
	if strings.TrimSpace(sessionID) == "" || windowID == 0 {
		return nil, errors.New("invalid session or window id")
	}

	m.mu.Lock()
	if m.active == nil || m.active.id != sessionID {
		m.mu.Unlock()
		return nil, errNoScreenshotSession
	}
	if cached, ok := m.active.winLayers[windowID]; ok && cached != nil && cached.img != nil {
		b := cached.img.Bounds()
		m.mu.Unlock()
		return &model.ScreenshotWindowLayerInfo{
			WindowID:    windowID,
			LayerURL:    fmt.Sprintf("/local-assets/screenshot/%s/window/%d.png", sessionID, windowID),
			PixelWidth:  b.Dx(),
			PixelHeight: b.Dy(),
		}, nil
	}
	m.mu.Unlock()

	captured, err := m.capturer.CaptureWindow(windowID)
	if err != nil {
		return nil, err
	}
	if captured == nil || captured.Image == nil {
		return nil, errors.New("独立窗口图像为空")
	}

	pngBytes, err := encodeFastPNG(captured.Image)
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.active == nil || m.active.id != sessionID {
		return nil, errNoScreenshotSession
	}
	m.active.winLayers[windowID] = &cachedWindowLayer{
		img:      captured.Image,
		pngBytes: pngBytes,
	}
	b := captured.Image.Bounds()
	return &model.ScreenshotWindowLayerInfo{
		WindowID:    windowID,
		LayerURL:    fmt.Sprintf("/local-assets/screenshot/%s/window/%d.png", sessionID, windowID),
		PixelWidth:  b.Dx(),
		PixelHeight: b.Dy(),
	}, nil
}

func (m *ScreenshotManager) FinishScreenshotAndHide(ctx context.Context, input model.ScreenshotSelectionInput, winCtrl WindowController) error {
	err := m.FinishSession(ctx, input)
	if err == nil && winCtrl != nil {
		winCtrl.HideScreenshotOverlay()
	}
	return err
}

func (m *ScreenshotManager) FinishSession(ctx context.Context, input model.ScreenshotSelectionInput) error {
	if m == nil {
		return errScreenshotNotAllowed
	}

	m.mu.Lock()
	sess := m.active
	if sess == nil || (input.SessionID != "" && sess.id != input.SessionID) {
		m.mu.Unlock()
		return errNoScreenshotSession
	}
	var cachedWinImg *image.NRGBA
	if input.WindowID != 0 {
		if layer, ok := sess.winLayers[input.WindowID]; ok && layer != nil {
			cachedWinImg = layer.img
		}
	}
	winRect, hasWinRect := sess.winRectByID[input.WindowID]
	dispImg := sess.display.Image
	m.mu.Unlock()

	if dispImg == nil {
		return errors.New("屏幕底图缺失")
	}

	var finalImg *image.NRGBA
	var cropErr error

	switch input.Mode {
	case "fullscreen":
		finalImg = dispImg

	case "window":
		winImg := cachedWinImg
		if winImg == nil && input.WindowID != 0 && m.capturer != nil {
			if cw, err := m.capturer.CaptureWindow(input.WindowID); err == nil && cw != nil && cw.Image != nil {
				winImg = cw.Image
			}
		}

		if winImg != nil {
			noCustomRect := input.W <= 0 || input.H <= 0
			matchesFullWindow := hasWinRect &&
				absInt(input.X-winRect.X) <= 2 &&
				absInt(input.Y-winRect.Y) <= 2 &&
				absInt(input.W-winRect.W) <= 2 &&
				absInt(input.H-winRect.H) <= 2

			if noCustomRect || matchesFullWindow {
				finalImg = winImg
			} else if hasWinRect && winRect.W > 0 && winRect.H > 0 &&
				input.X >= winRect.X-2 &&
				input.Y >= winRect.Y-2 &&
				input.X+input.W <= winRect.X+winRect.W+2 &&
				input.Y+input.H <= winRect.Y+winRect.H+2 {
				// 用户在窗口范围内微调了边界：直接在无遮挡独立窗口图层上按比例裁切
				sx := float64(winImg.Bounds().Dx()) / float64(winRect.W)
				sy := float64(winImg.Bounds().Dy()) / float64(winRect.H)
				wx0 := int(math.Round(float64(max(0, input.X-winRect.X)) * sx))
				wy0 := int(math.Round(float64(max(0, input.Y-winRect.Y)) * sy))
				wx1 := int(math.Round(float64(input.X+input.W-winRect.X) * sx))
				wy1 := int(math.Round(float64(input.Y+input.H-winRect.Y) * sy))
				finalImg, cropErr = cropNRGBA(winImg, image.Rect(wx0, wy0, wx1, wy1))
			} else {
				// 用户将选区拖出了该窗口外部：自动回退为全屏底图裁切
				finalImg, cropErr = cropNRGBA(dispImg, image.Rect(input.X, input.Y, input.X+input.W, input.Y+input.H))
			}
		} else {
			// 独立图层不可用时回退为底图裁切
			rx, ry, rw, rh := input.X, input.Y, input.W, input.H
			if (rw <= 0 || rh <= 0) && hasWinRect {
				rx, ry, rw, rh = winRect.X, winRect.Y, winRect.W, winRect.H
			}
			finalImg, cropErr = cropNRGBA(dispImg, image.Rect(rx, ry, rx+rw, ry+rh))
		}

	default:
		finalImg, cropErr = cropNRGBA(dispImg, image.Rect(input.X, input.Y, input.X+input.W, input.Y+input.H))
	}

	if cropErr != nil {
		return cropErr
	}
	if finalImg == nil {
		return errors.New("生成截图结果为空")
	}

	pngBytes, err := encodeStandardPNG(finalImg)
	if err != nil {
		return fmt.Errorf("编码截图 PNG 失败: %w", err)
	}

	m.CancelSession(sess.id)

	if m.clipboard != nil {
		if err := m.clipboard.WriteFormats([]platform.FormatData{
			{UTI: "public.png", Bytes: pngBytes},
		}, nil, true); err != nil {
			return fmt.Errorf("写入系统剪贴板失败: %w", err)
		}
	}
	if m.svc != nil {
		if err := m.svc.Ingest(ctx, capture.IngestPayload{
			PrimaryType:   model.TypeImage,
			RawImageBytes: pngBytes,
			PreviewMeta:   map[string]any{},
			SourceApp: platform.AppInfo{
				BundleID: model.AppBundleID,
				Name:     "ClipGear",
			},
		}); err != nil {
			return fmt.Errorf("保存截图至历史记录失败: %w", err)
		}
	}
	return nil
}

func (m *ScreenshotManager) ServeAsset(w http.ResponseWriter, r *http.Request, subPath string) {
	if m == nil {
		http.NotFound(w, r)
		return
	}
	// subPath format: "<sessionID>/display.png" or "<sessionID>/window/<windowID>.png"
	parts := strings.Split(strings.Trim(subPath, "/"), "/")
	if len(parts) < 2 || parts[0] == "" {
		http.Error(w, "bad screenshot asset path", http.StatusBadRequest)
		return
	}
	sessionID := parts[0]

	m.mu.Lock()
	sess := m.active
	if sess == nil || sess.id != sessionID {
		m.mu.Unlock()
		http.NotFound(w, r)
		return
	}

	var data []byte
	if len(parts) == 2 && parts[1] == "display.png" {
		data = sess.displayPNG
	} else if len(parts) == 3 && parts[1] == "window" && strings.HasSuffix(parts[2], ".png") {
		winIDStr := strings.TrimSuffix(parts[2], ".png")
		winID, err := strconv.ParseUint(winIDStr, 10, 64)
		if err != nil || winID == 0 {
			m.mu.Unlock()
			http.Error(w, "invalid window id", http.StatusBadRequest)
			return
		}
		if layer, ok := sess.winLayers[winID]; ok && layer != nil {
			data = layer.pngBytes
		}
	} else {
		m.mu.Unlock()
		http.Error(w, "unknown screenshot asset", http.StatusBadRequest)
		return
	}
	m.mu.Unlock()

	if len(data) == 0 {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}
