package app

import (
	"context"
	"errors"
	"fmt"
	"image"
	"math"
	"strings"

	"clipgear/internal/capture"
	"clipgear/internal/config"
	"clipgear/internal/platform"
	"clipgear/pkg/model"
)

var (
	errColorPickerDisabled  = errors.New("屏幕取色功能未启用，请先在偏好设置中开启")
	errNoColorPickerSession = errors.New("当前没有进行中的取色会话")
)

func normalizeColorFormat(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case model.ColorFormatRGB:
		return model.ColorFormatRGB
	case model.ColorFormatHSL:
		return model.ColorFormatHSL
	default:
		return model.ColorFormatHEX
	}
}

func rgbToHSL(r, g, b uint8) (h, s, l int) {
	rf := float64(r) / 255.0
	gf := float64(g) / 255.0
	bf := float64(b) / 255.0

	maxC := max(rf, max(gf, bf))
	minC := min(rf, min(gf, bf))
	delta := maxC - minC

	lf := (maxC + minC) / 2.0
	var hf, sf float64
	if delta > 0 {
		if lf > 0.5 {
			sf = delta / (2.0 - maxC - minC)
		} else {
			sf = delta / (maxC + minC)
		}
		switch maxC {
		case rf:
			hf = (gf - bf) / delta
			if gf < bf {
				hf += 6.0
			}
		case gf:
			hf = (bf-rf)/delta + 2.0
		default:
			hf = (rf-gf)/delta + 4.0
		}
		hf *= 60.0
	}

	h = int(math.Round(hf)) % 360
	if h < 0 {
		h += 360
	}
	s = int(math.Round(sf * 100.0))
	l = int(math.Round(lf * 100.0))
	return h, s, l
}

func FormatRGBColor(r, g, b uint8, format string) (formatted, hexStr, rgbStr, hslStr string) {
	hexStr = fmt.Sprintf("#%02X%02X%02X", r, g, b)
	rgbStr = fmt.Sprintf("rgb(%d, %d, %d)", r, g, b)
	h, s, l := rgbToHSL(r, g, b)
	hslStr = fmt.Sprintf("hsl(%d, %d%%, %d%%)", h, s, l)

	switch normalizeColorFormat(format) {
	case model.ColorFormatRGB:
		formatted = rgbStr
	case model.ColorFormatHSL:
		formatted = hslStr
	default:
		formatted = hexStr
	}
	return formatted, hexStr, rgbStr, hslStr
}

func samplePixelFromNRGBA(img *image.NRGBA, x, y int, format string) (*model.ColorSample, error) {
	if img == nil {
		return nil, errors.New("屏幕图像数据为空")
	}
	b := img.Bounds()
	w := b.Dx()
	h := b.Dy()
	if w <= 0 || h <= 0 {
		return nil, errors.New("无效的屏幕图像尺寸")
	}
	cx := max(0, min(x, w-1))
	cy := max(0, min(y, h-1))
	c := img.NRGBAAt(b.Min.X+cx, b.Min.Y+cy)
	formatted, hexStr, rgbStr, hslStr := FormatRGBColor(c.R, c.G, c.B, format)
	return &model.ColorSample{
		X:         cx,
		Y:         cy,
		R:         c.R,
		G:         c.G,
		B:         c.B,
		HEX:       hexStr,
		RGB:       rgbStr,
		HSL:       hslStr,
		Formatted: formatted,
	}, nil
}

func (m *ScreenshotManager) buildColorPickerSessionInfo(sess *screenshotSession, format string) *model.ColorPickerSessionInfo {
	if sess == nil || sess.display == nil || sess.display.Image == nil {
		return nil
	}
	scale := sess.display.ScaleFactor
	if scale <= 0 {
		scale = 1.0
	}
	return &model.ColorPickerSessionInfo{
		SessionID:   sess.id,
		DisplayURL:  fmt.Sprintf("/local-assets/screenshot/%s/display.png", sess.id),
		PixelWidth:  sess.display.Image.Bounds().Dx(),
		PixelHeight: sess.display.Image.Bounds().Dy(),
		ScaleFactor: scale,
		Format:      normalizeColorFormat(format),
	}
}

func (m *ScreenshotManager) StartColorPickerSession() (*model.ColorPickerSessionInfo, *platform.CapturedDisplay, error) {
	if m == nil || m.capturer == nil {
		return nil, nil, errScreenshotNotAllowed
	}
	preferredFormat := model.ColorFormatHEX
	if m.cfgMgr != nil {
		cfg := m.cfgMgr.Get()
		if !cfg.ColorPickerEnabled {
			return nil, nil, errColorPickerDisabled
		}
		preferredFormat = normalizeColorFormat(cfg.ColorPickerFormat)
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
		return nil, nil, fmt.Errorf("编码屏幕底图失败: %w", err)
	}

	sid, err := model.NewID()
	if err != nil {
		return nil, nil, err
	}

	sess := &screenshotSession{
		id:         sid,
		kind:       "colorpicker",
		display:    disp,
		displayPNG: dispPNG,
		winLayers:  make(map[uint64]*cachedWindowLayer),
	}

	m.mu.Lock()
	m.active = sess
	m.mu.Unlock()

	return m.buildColorPickerSessionInfo(sess, preferredFormat), disp, nil
}

func (m *ScreenshotManager) GetActiveColorPickerSession() *model.ColorPickerSessionInfo {
	if m == nil {
		return nil
	}
	preferredFormat := model.ColorFormatHEX
	if m.cfgMgr != nil {
		preferredFormat = normalizeColorFormat(m.cfgMgr.Get().ColorPickerFormat)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.active == nil || m.active.kind != "colorpicker" {
		return nil
	}
	return m.buildColorPickerSessionInfo(m.active, preferredFormat)
}

func (m *ScreenshotManager) CancelColorPickerSession(sessionID string) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.active == nil || m.active.kind != "colorpicker" {
		return
	}
	if sessionID == "" || m.active.id == sessionID {
		m.active = nil
	}
}

func (m *ScreenshotManager) SampleColorPixel(sessionID string, x, y int) (*model.ColorSample, error) {
	if m == nil {
		return nil, errScreenshotNotAllowed
	}
	preferredFormat := model.ColorFormatHEX
	if m.cfgMgr != nil {
		preferredFormat = normalizeColorFormat(m.cfgMgr.Get().ColorPickerFormat)
	}
	m.mu.Lock()
	sess := m.active
	if sess == nil || sess.kind != "colorpicker" || (sessionID != "" && sess.id != sessionID) {
		m.mu.Unlock()
		return nil, errNoColorPickerSession
	}
	dispImg := sess.display.Image
	m.mu.Unlock()

	return samplePixelFromNRGBA(dispImg, x, y, preferredFormat)
}

func (m *ScreenshotManager) FinishColorPickAndHide(ctx context.Context, input model.ColorPickInput, winCtrl WindowController) (*model.ColorSample, error) {
	sample, err := m.FinishColorPick(ctx, input)
	if err == nil && winCtrl != nil {
		winCtrl.HideColorPickerOverlay()
	}
	return sample, err
}

func (m *ScreenshotManager) FinishColorPick(ctx context.Context, input model.ColorPickInput) (*model.ColorSample, error) {
	if m == nil {
		return nil, errScreenshotNotAllowed
	}
	targetFormat := normalizeColorFormat(input.Format)
	if strings.TrimSpace(input.Format) == "" && m.cfgMgr != nil {
		targetFormat = normalizeColorFormat(m.cfgMgr.Get().ColorPickerFormat)
	}

	m.mu.Lock()
	sess := m.active
	if sess == nil || sess.kind != "colorpicker" || (input.SessionID != "" && sess.id != input.SessionID) {
		m.mu.Unlock()
		return nil, errNoColorPickerSession
	}
	dispImg := sess.display.Image
	sessID := sess.id
	m.mu.Unlock()

	sample, err := samplePixelFromNRGBA(dispImg, input.X, input.Y, targetFormat)
	if err != nil {
		return nil, err
	}

	m.CancelColorPickerSession(sessID)

	if m.cfgMgr != nil && m.cfgMgr.Get().ColorPickerFormat != targetFormat {
		_, _ = m.cfgMgr.Update(func(c *config.AppConfig) error {
			c.ColorPickerFormat = targetFormat
			return nil
		})
	}

	if m.clipboard != nil {
		if err := m.clipboard.WriteFormats([]platform.FormatData{
			{UTI: "public.utf8-plain-text", Bytes: []byte(sample.Formatted)},
		}, nil, true); err != nil {
			return nil, fmt.Errorf("写入系统剪贴板失败: %w", err)
		}
	}

	if m.svc != nil {
		primaryType, previewMeta := capture.ClassifyTextValue(sample.Formatted)
		if err := m.svc.Ingest(ctx, capture.IngestPayload{
			PrimaryType: primaryType,
			PlainText:   sample.Formatted,
			PreviewMeta: previewMeta,
			SourceApp: platform.AppInfo{
				BundleID: model.AppBundleID,
				Name:     "ClipGear",
			},
		}); err != nil {
			return nil, fmt.Errorf("保存颜色至历史记录失败: %w", err)
		}
	}

	return sample, nil
}
