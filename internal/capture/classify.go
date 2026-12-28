package capture

import (
	"fmt"
	"math"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"clipgear/internal/platform"
	"clipgear/pkg/model"
)

type IngestPayload struct {
	PrimaryType   model.PrimaryType
	PlainText     string
	PreviewMeta   map[string]any
	RawImageBytes []byte
	FileURLs      []string
	StagedFiles   map[string]string
	ExtraFormats  []platform.FormatData
	SourceApp     platform.AppInfo
}

var (
	hexColorRe    = regexp.MustCompile(`^#(?:[0-9a-fA-F]{3}|[0-9a-fA-F]{6}|[0-9a-fA-F]{8})$`)
	rgbColorRe    = regexp.MustCompile(`^rgba?\(\s*(\d{1,3})\s*,\s*(\d{1,3})\s*,\s*(\d{1,3})(?:\s*,\s*([01](?:\.\d+)?|\.\d+))?\s*\)$`)
	hslColorRe    = regexp.MustCompile(`^hsla?\(\s*(\d{1,3})\s*,\s*(\d{1,3})%\s*,\s*(\d{1,3})%(?:\s*,\s*([01](?:\.\d+)?|\.\d+))?\s*\)$`)
	cssBgRe       = regexp.MustCompile(`(?i)background(?:-color)?\s*:\s*(#[0-9a-fA-F]{3,8}|rgba?\([^);"'<>]+\))`)
	cssFgRe       = regexp.MustCompile(`(?i)(?:^|[;"'\s])color\s*:\s*(#[0-9a-fA-F]{3,8}|rgba?\([^);"'<>]+\))`)
	rtfColorTblRe = regexp.MustCompile(`\{\\colortbl([^}]*)\}`)
	rtfRGBEntryRe = regexp.MustCompile(`\\red(\d+)\\green(\d+)\\blue(\d+)`)
	rtfFgIdxRe    = regexp.MustCompile(`\\cf(\d+)\b`)
	rtfBgIdxRe    = regexp.MustCompile(`\\(?:cb|chcbpat|highlight)(\d+)\b`)
)

func hslToRGB(h, s, l float64) (int, int, int) {
	s /= 100
	l /= 100
	c := (1 - math.Abs(2*l-1)) * s
	x := c * (1 - math.Abs(math.Mod(h/60.0, 2)-1))
	m := l - c/2
	var r1, g1, b1 float64
	switch {
	case h < 60:
		r1, g1, b1 = c, x, 0
	case h < 120:
		r1, g1, b1 = x, c, 0
	case h < 180:
		r1, g1, b1 = 0, c, x
	case h < 240:
		r1, g1, b1 = 0, x, c
	case h < 300:
		r1, g1, b1 = x, 0, c
	default:
		r1, g1, b1 = c, 0, x
	}
	return int(math.Round((r1 + m) * 255)), int(math.Round((g1 + m) * 255)), int(math.Round((b1 + m) * 255))
}

func parseAlpha(raw string) (string, bool) {
	if raw == "" {
		return "1", true
	}
	af, err := strconv.ParseFloat(raw, 64)
	if err != nil || af < 0 || af > 1 {
		return "", false
	}
	return raw, true
}

func parseColorLiteral(trimmed string) (map[string]any, bool) {
	if strings.ContainsAny(trimmed, "\r\n") {
		return nil, false
	}
	if hexColorRe.MatchString(trimmed) {
		rawHex := strings.ToUpper(trimmed[1:])
		var r, g, b uint64
		alpha := "1"
		switch len(rawHex) {
		case 3:
			r, _ = strconv.ParseUint(strings.Repeat(string(rawHex[0]), 2), 16, 8)
			g, _ = strconv.ParseUint(strings.Repeat(string(rawHex[1]), 2), 16, 8)
			b, _ = strconv.ParseUint(strings.Repeat(string(rawHex[2]), 2), 16, 8)
			rawHex = fmt.Sprintf("%02X%02X%02X", r, g, b)
		case 6:
			r, _ = strconv.ParseUint(rawHex[0:2], 16, 8)
			g, _ = strconv.ParseUint(rawHex[2:4], 16, 8)
			b, _ = strconv.ParseUint(rawHex[4:6], 16, 8)
		case 8:
			r, _ = strconv.ParseUint(rawHex[0:2], 16, 8)
			g, _ = strconv.ParseUint(rawHex[2:4], 16, 8)
			b, _ = strconv.ParseUint(rawHex[4:6], 16, 8)
			aByte, _ := strconv.ParseUint(rawHex[6:8], 16, 8)
			alpha = strconv.FormatFloat(math.Round((float64(aByte)/255.0)*100)/100, 'f', -1, 64)
		}
		return map[string]any{
			"hex":  "#" + rawHex[:6],
			"rgba": fmt.Sprintf("rgba(%d, %d, %d, %s)", r, g, b, alpha),
			"raw":  trimmed,
		}, true
	}
	if m := rgbColorRe.FindStringSubmatch(trimmed); len(m) == 5 {
		r, _ := strconv.Atoi(m[1])
		g, _ := strconv.Atoi(m[2])
		b, _ := strconv.Atoi(m[3])
		a, ok := parseAlpha(m[4])
		if ok && r <= 255 && g <= 255 && b <= 255 {
			return map[string]any{
				"hex":  fmt.Sprintf("#%02X%02X%02X", r, g, b),
				"rgba": fmt.Sprintf("rgba(%d, %d, %d, %s)", r, g, b, a),
				"raw":  trimmed,
			}, true
		}
	}
	if m := hslColorRe.FindStringSubmatch(trimmed); len(m) == 5 {
		h, _ := strconv.Atoi(m[1])
		s, _ := strconv.Atoi(m[2])
		l, _ := strconv.Atoi(m[3])
		a, ok := parseAlpha(m[4])
		if ok && h <= 360 && s <= 100 && l <= 100 {
			r, g, b := hslToRGB(float64(h), float64(s), float64(l))
			return map[string]any{
				"hex":  fmt.Sprintf("#%02X%02X%02X", r, g, b),
				"rgba": fmt.Sprintf("rgba(%d, %d, %d, %s)", r, g, b, a),
				"raw":  trimmed,
			}, true
		}
	}
	return nil, false
}

func ClassifyTextValue(plainText string) (model.PrimaryType, map[string]any) {
	trimmed := strings.TrimSpace(plainText)
	if trimmed != "" && !strings.ContainsAny(trimmed, " \t\r\n") {
		if strings.HasPrefix(trimmed, "http://") || strings.HasPrefix(trimmed, "https://") {
			if u, err := url.Parse(trimmed); err == nil && u.Host != "" {
				return model.TypeLink, map[string]any{
					"host":   u.Host,
					"scheme": u.Scheme,
				}
			}
		}
	}
	if colorMeta, ok := parseColorLiteral(trimmed); ok {
		return model.TypeColor, colorMeta
	}
	return model.TypeText, map[string]any{}
}

func extractHTMLColors(htmlBytes []byte) map[string]any {
	meta := map[string]any{}
	s := string(htmlBytes)
	if m := cssFgRe.FindStringSubmatch(s); len(m) == 2 {
		meta["textColor"] = strings.TrimSpace(m[1])
	}
	if m := cssBgRe.FindStringSubmatch(s); len(m) == 2 {
		bg := strings.ToLower(strings.TrimSpace(m[1]))
		if bg != "transparent" && bg != "rgba(0, 0, 0, 0)" && bg != "rgba(0,0,0,0)" {
			meta["bgColor"] = strings.TrimSpace(m[1])
		}
	}
	return meta
}

func extractRTFColors(rtfBytes []byte) map[string]any {
	meta := map[string]any{}
	s := string(rtfBytes)
	tblMatch := rtfColorTblRe.FindStringSubmatch(s)
	if len(tblMatch) != 2 {
		return meta
	}
	parts := strings.Split(tblMatch[1], ";")
	palette := make([]string, 0, len(parts))
	for _, entry := range parts {
		if m := rtfRGBEntryRe.FindStringSubmatch(entry); len(m) == 4 {
			r, _ := strconv.Atoi(m[1])
			g, _ := strconv.Atoi(m[2])
			b, _ := strconv.Atoi(m[3])
			palette = append(palette, fmt.Sprintf("#%02X%02X%02X", r, g, b))
		} else {
			palette = append(palette, "")
		}
	}
	body := s[strings.Index(s, tblMatch[0])+len(tblMatch[0]):]
	if m := rtfFgIdxRe.FindStringSubmatch(body); len(m) == 2 {
		if idx, err := strconv.Atoi(m[1]); err == nil && idx >= 0 && idx < len(palette) && palette[idx] != "" {
			meta["textColor"] = palette[idx]
		}
	}
	if m := rtfBgIdxRe.FindStringSubmatch(body); len(m) == 2 {
		if idx, err := strconv.Atoi(m[1]); err == nil && idx >= 0 && idx < len(palette) && palette[idx] != "" {
			meta["bgColor"] = palette[idx]
		}
	}
	return meta
}

func crossPlatformBaseName(raw string) string {
	s := strings.TrimRight(strings.TrimSpace(raw), `/\`)
	if s == "" {
		return ""
	}
	if idx := strings.LastIndexAny(s, `/\`); idx >= 0 {
		s = s[idx+1:]
	}
	return s
}

func isFileURLFallbackPlainText(plainText string, filePath string, isTempPath bool) bool {
	trimmed := strings.TrimSpace(plainText)
	if trimmed == "" {
		return true
	}
	if strings.ContainsAny(trimmed, "\r\n") {
		return false
	}
	base := crossPlatformBaseName(filePath)
	if base != "" && strings.EqualFold(trimmed, base) {
		return true
	}
	if strings.EqualFold(trimmed, filePath) {
		return true
	}
	if ext := filepath.Ext(base); ext != "" && strings.EqualFold(trimmed, strings.TrimSuffix(base, ext)) {
		return true
	}
	if strings.HasPrefix(strings.ToLower(trimmed), "file://") {
		if u, err := url.Parse(trimmed); err == nil && u.Path != "" {
			if strings.EqualFold(u.Path, filePath) || strings.EqualFold(strings.TrimPrefix(u.Path, "/"), filePath) {
				return true
			}
		}
	}
	// QQ NT 等聊天客户端复制缓存图片时，可能额外写入合成图片文件名（如 QQ_1792375700752.png）作为纯文本兜底
	if isTempPath && !strings.ContainsAny(trimmed, " \t/\\") && model.HasImageFileExtension(trimmed) {
		return true
	}
	return false
}

// ClassifySnapshot 执行纯内存分类，绝不触发任何磁盘 I/O
func ClassifySnapshot(snap platform.RawSnapshot, maxBlobBytes int64, maxTextBytes int64) (payload IngestPayload, ok bool, droppedOversize bool) {
	return ClassifySnapshotWithSource(snap, platform.AppInfo{}, maxBlobBytes, maxTextBytes)
}

// ClassifySnapshotWithSource 结合来源应用与多格式载荷执行纯内存分类，区分真实文件复制与附带临时文件路径的图片复制。
func ClassifySnapshotWithSource(
	snap platform.RawSnapshot,
	srcApp platform.AppInfo,
	maxBlobBytes int64,
	maxTextBytes int64,
) (payload IngestPayload, ok bool, droppedOversize bool) {
	var plainText string
	var hasPlain bool
	var sawNonEmptyRawText bool
	var directImgBytes []byte
	var directImgPriority int
	var tiffBytes []byte
	var extraFormats []platform.FormatData
	var htmlBytes, rtfBytes []byte
	hasRich := false
	oversized := false

	for _, f := range snap.Formats {
		if len(f.Bytes) == 0 {
			continue
		}
		switch f.UTI {
		case "public.utf8-plain-text":
			if strings.TrimSpace(string(f.Bytes)) != "" {
				sawNonEmptyRawText = true
			}
			if int64(len(f.Bytes)) <= maxTextBytes {
				plainText = string(f.Bytes)
				hasPlain = true
			} else {
				oversized = true
			}
		case "public.png":
			if int64(len(f.Bytes)) <= maxBlobBytes {
				if directImgPriority < 2 {
					directImgBytes = f.Bytes
					directImgPriority = 2
				}
			} else {
				oversized = true
			}
		case "public.jpeg", "com.compuserve.gif", "org.webmproject.webp", "com.microsoft.bmp":
			if int64(len(f.Bytes)) <= maxBlobBytes {
				if directImgPriority < 1 {
					directImgBytes = f.Bytes
					directImgPriority = 1
				}
			} else {
				oversized = true
			}
		case "public.tiff":
			if int64(len(f.Bytes)) <= maxBlobBytes {
				tiffBytes = f.Bytes
			} else {
				oversized = true
			}
		case "public.html":
			if int64(len(f.Bytes)) <= maxBlobBytes {
				hasRich = true
				htmlBytes = f.Bytes
				extraFormats = append(extraFormats, f)
			} else {
				oversized = true
			}
		case "public.rtf":
			if int64(len(f.Bytes)) <= maxBlobBytes {
				hasRich = true
				rtfBytes = f.Bytes
				extraFormats = append(extraFormats, f)
			} else {
				oversized = true
			}
		}
	}

	imgBytes := directImgBytes
	if len(imgBytes) == 0 {
		imgBytes = tiffBytes
	}

	// 1. 文件引用判定：兼顾 Finder/资源管理器真实文件复制与微信/QQ/Electron/远控复制图片附带临时文件
	if len(snap.FileURLs) > 0 {
		filtered := make([]string, 0, len(snap.FileURLs))
		sawVirtualPlaceholder := false
		for _, rawPath := range snap.FileURLs {
			if model.IsVirtualPlaceholderFilePath(rawPath) {
				sawVirtualPlaceholder = true
				continue
			}
			filtered = append(filtered, rawPath)
		}
		normFiles := model.NormalizeFilePaths(filtered)
		if len(normFiles) > 0 {
			first := normFiles[0]
			// 非文件管理器下复制单张图片时，许多应用（微信/QQ/Telegram/Electron/通用剪贴板）会同时写入原生图片位图与缓存/临时文件路径，
			// 部分客户端（如 macOS QQ NT）还会附带文件名纯文本兜底：此时直接按纯图片采集，避免把缓存图片误录为 TypeFile。
			if len(normFiles) == 1 && !model.IsFileManagerApp(srcApp.BundleID, srcApp.Name) {
				isTempPath := model.IsTemporaryClipboardFilePath(first)
				hasImgExt := model.HasImageFileExtension(first)
				canBeTempImage := hasImgExt || filepath.Ext(crossPlatformBaseName(first)) == ""
				allowPlainText := !sawNonEmptyRawText || (hasPlain && isFileURLFallbackPlainText(plainText, first, isTempPath))
				if allowPlainText {
					if len(directImgBytes) > 0 && (hasImgExt || (isTempPath && canBeTempImage)) {
						return IngestPayload{
							PrimaryType:   model.TypeImage,
							RawImageBytes: directImgBytes,
							PreviewMeta:   map[string]any{},
						}, true, oversized
					}
					if len(tiffBytes) > 0 && isTempPath && canBeTempImage {
						return IngestPayload{
							PrimaryType:   model.TypeImage,
							RawImageBytes: tiffBytes,
							PreviewMeta:   map[string]any{},
						}, true, oversized
					}
				}
			}

			var stagedForFiles map[string]string
			if len(snap.StagedFiles) > 0 {
				for _, nf := range normFiles {
					if sp, exists := snap.StagedFiles[nf]; exists && sp != "" {
						if stagedForFiles == nil {
							stagedForFiles = make(map[string]string, len(normFiles))
						}
						stagedForFiles[nf] = sp
					}
				}
			}

			return IngestPayload{
				PrimaryType: model.TypeFile,
				PlainText:   strings.Join(normFiles, "\n"),
				FileURLs:    normFiles,
				StagedFiles: stagedForFiles,
				PreviewMeta: map[string]any{
					"count":     len(normFiles),
					"firstName": filepath.Base(first),
					"firstPath": first,
					"isDir":     false,
				},
			}, true, false
		}
		if sawVirtualPlaceholder {
			return IngestPayload{}, false, false
		}
	}

	// 2. 第二优先级：纯图片（原始快照不存在非空文本时才判定为纯图片）
	if len(imgBytes) > 0 && !sawNonEmptyRawText {
		return IngestPayload{
			PrimaryType:   model.TypeImage,
			RawImageBytes: imgBytes,
			PreviewMeta:   map[string]any{},
		}, true, oversized
	}

	// 3. 文本族细分
	if hasPlain && strings.TrimSpace(plainText) != "" {
		tType, meta := ClassifyTextValue(plainText)
		if tType == model.TypeText && hasRich {
			tType = model.TypeRichText
			if len(htmlBytes) > 0 {
				meta = extractHTMLColors(htmlBytes)
			}
			if len(meta) == 0 && len(rtfBytes) > 0 {
				meta = extractRTFColors(rtfBytes)
			}
		}
		return IngestPayload{
			PrimaryType:  tType,
			PlainText:    plainText,
			PreviewMeta:  meta,
			ExtraFormats: extraFormats,
		}, true, oversized
	}

	return IngestPayload{}, false, oversized
}
