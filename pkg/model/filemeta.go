package model

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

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

// IsVirtualPlaceholderFilePath 识别远程控制软件（如网易 UU 远程 .uuremote_*）写入系统剪贴板的虚拟占位哨兵文件。
func IsVirtualPlaceholderFilePath(p string) bool {
	base := strings.ToLower(strings.TrimSpace(crossPlatformBaseName(p)))
	if base == "" {
		return false
	}
	return strings.HasPrefix(base, ".uuremote_")
}

var transientEpochHexNameRe = regexp.MustCompile(`^[12]\d{12,18}[_-]([0-9a-fA-F-]{8,})$`)

// IsFileManagerApp 判断来源应用是否为桌面文件管理器（Finder / Windows Explorer 等）。
// 用户在文件管理器中显式复制图片文件时，应保留为 TypeFile 而非转为纯图片。
func IsFileManagerApp(bundleID, appName string) bool {
	id := strings.ToLower(strings.TrimSpace(bundleID))
	if strings.HasPrefix(id, "exe:") {
		id = strings.TrimPrefix(id, "exe:")
	}
	switch id {
	case "com.apple.finder",
		"com.cocoatech.pathfinder",
		"com.binarynights.forklift",
		"com.binarynights.forklift-3",
		"com.binarynights.forklift4",
		"org.yanex.marta",
		"com.eltima.cmd1",
		"info.filesmanager.files",
		"com.jinghaoshe.qspace",
		"com.jinghaoshe.qspace.pro",
		"org.gnome.nautilus",
		"org.gnome.files",
		"org.kde.dolphin",
		"io.elementary.files",
		"org.xfce.thunar":
		return true
	}
	exeBase := strings.ToLower(crossPlatformBaseName(id))
	switch exeBase {
	case "explorer.exe",
		"totalcmd.exe",
		"totalcmd64.exe",
		"dopus.exe",
		"files.exe",
		"xyplorer.exe",
		"onecommander.exe",
		"everything.exe",
		"q-dir.exe",
		"freecommander.exe",
		"nautilus",
		"thunar",
		"dolphin",
		"nemo",
		"caja",
		"pcmanfm",
		"pcmanfm-qt",
		"spacefm",
		"krusader",
		"doublecmd":
		return true
	}
	switch strings.ToLower(strings.TrimSpace(appName)) {
	case "finder", "访达", "windows explorer", "file explorer", "文件资源管理器", "files", "nautilus", "thunar", "dolphin", "文件":
		return true
	}
	return false
}

// HasImageFileExtension 判断文件路径是否带有常见栅格图片扩展名。
func HasImageFileExtension(p string) bool {
	base := strings.ToLower(strings.TrimSpace(crossPlatformBaseName(p)))
	ext := filepath.Ext(base)
	switch ext {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".tif", ".tiff":
		return true
	default:
		return false
	}
}

// IsTransientGeneratedFileName 识别跨端剪贴板/远控/聊天工具落盘中转自动生成的临时文件名
//（例如 `<13~19位毫秒/微秒/纳秒时间戳>_<UUID/Hex>` 或 `clipboard-*` / `pasteboard_*`）。
func IsTransientGeneratedFileName(p string) bool {
	base := strings.TrimSpace(crossPlatformBaseName(p))
	if base == "" {
		return false
	}
	stem := base
	if ext := filepath.Ext(base); ext != "" && len(ext) <= 10 {
		stem = strings.TrimSuffix(base, ext)
	}
	if m := transientEpochHexNameRe.FindStringSubmatch(stem); len(m) == 2 {
		suffix := m[1]
		for i := 0; i < len(suffix); i++ {
			c := suffix[i]
			if (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F') || c == '-' {
				return true
			}
		}
	}
	lowerStem := strings.ToLower(stem)
	for _, prefix := range []string{
		"clipboard_", "clipboard-",
		"pasteboard_", "pasteboard-",
		"temp_image_", "tmp_img_",
	} {
		if strings.HasPrefix(lowerStem, prefix) {
			return true
		}
	}
	return false
}

// IsExternalAppContainerPath 判断文件路径是否位于其他 macOS 沙盒应用的私有容器目录
//（~/Library/Containers/<bundle-id>/... 或 ~/Library/Group Containers/<group-id>/...）。
// 此类路径受 macOS App Sandbox 与 App Data TCC 隔离保护：一旦脱离原应用写入 NSPasteboard 时的临时安全作用域令牌，
// ClipGear 或接收粘贴的外部目标应用将因无沙盒扩展令牌而无法直接读取原路径。
func IsExternalAppContainerPath(p string) bool {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return false
	}
	norm := strings.ToLower(strings.ReplaceAll(trimmed, `\`, `/`))
	selfID := strings.ToLower(AppBundleID)
	for _, marker := range []string{"/library/containers/", "/library/group containers/"} {
		idx := strings.Index(norm, marker)
		if idx < 0 {
			continue
		}
		rest := norm[idx+len(marker):]
		slash := strings.IndexByte(rest, '/')
		var containerID string
		if slash >= 0 {
			containerID = strings.TrimSpace(rest[:slash])
		} else {
			containerID = strings.TrimSpace(rest)
		}
		if containerID == "" {
			continue
		}
		if containerID == selfID || strings.HasSuffix(containerID, "."+selfID) {
			return false
		}
		return true
	}
	return false
}

// IsTemporaryClipboardFilePath 判断文件路径是否属于系统临时目录、IM/远控软件剪贴板中转缓存目录，或自动生成的临时中转文件名。
func IsTemporaryClipboardFilePath(p string) bool {
	trimmed := strings.TrimSpace(p)
	if trimmed == "" {
		return false
	}
	if IsTransientGeneratedFileName(trimmed) {
		return true
	}
	norm := strings.ToLower(strings.ReplaceAll(trimmed, `\`, `/`))
	if sysTmp := strings.TrimSpace(os.TempDir()); sysTmp != "" {
		normTmp := strings.TrimRight(strings.ToLower(strings.ReplaceAll(sysTmp, `\`, `/`)), `/`)
		if normTmp != "" && normTmp != "/" && strings.HasPrefix(norm, normTmp+"/") {
			return true
		}
	}
	for _, rootPrefix := range []string{
		"/tmp/",
		"/private/tmp/",
		"/var/tmp/",
		"/var/folders/",
		"/private/var/folders/",
	} {
		if strings.HasPrefix(norm, rootPrefix) {
			return true
		}
	}
	for _, seg := range []string{
		"/appdata/local/temp/",
		"/windows/temp/",
		"/imagetemp/",
		"/nt_temp/",
		"/nt_data/pic/",
		"/nt_data/emoji/",
		"/filestorage/temp/",
		"/com.apple.sharingd/",
		"/clipgear/staged_files/",
	} {
		if strings.Contains(norm, seg) {
			return true
		}
	}
	// 兼容微信 3.x / Windows 微信的 MessageTemp 目录，但严格排除 macOS 微信 3.x 真实接收文件子目录 (/Message/MessageTemp/<id>/File/...)
	if idx := strings.Index(norm, "/messagetemp/"); idx >= 0 {
		after := norm[idx+len("/messagetemp/"):]
		if !strings.Contains(after, "/file/") && !strings.HasPrefix(after, "file/") {
			return true
		}
	}
	for _, appKey := range []string{
		"com.tencent.qq",
		"tencent files",
		"nt_qq",
		"com.tencent.xinwechat",
		"xwechat_files",
		"uuremote",
		"todesk",
		"rustdesk",
	} {
		if strings.Contains(norm, appKey) &&
			(strings.Contains(norm, "/temp/") || strings.Contains(norm, "/cache/") || strings.Contains(norm, "/caches/")) {
			return true
		}
	}
	// IM 聊天图片缓存目录（严格排除 FileRecv / nt_data/File / FileStorage/File / msg/file 等真实接收文件目录）
	if (strings.Contains(norm, "tencent files") || strings.Contains(norm, "com.tencent.qq")) &&
		(strings.Contains(norm, "/image/c2c/") || strings.Contains(norm, "/image/group")) {
		return true
	}
	if strings.Contains(norm, "/filestorage/msgattach/") &&
		(strings.Contains(norm, "/image/") || strings.Contains(norm, "/thumb/")) {
		return true
	}
	if (strings.Contains(norm, "com.tencent.xinwechat") || strings.Contains(norm, "xwechat_files")) &&
		strings.Contains(norm, "/msg/attach/") &&
		(strings.Contains(norm, "/img/") || strings.Contains(norm, "/image/")) {
		return true
	}
	return false
}

func isWindowsReservedStem(stem string) bool {
	switch strings.ToUpper(strings.TrimSpace(stem)) {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return true
	default:
		return false
	}
}

// SanitizeFileName 清洗跨平台文件名，剥离路径穿越分隔符、控制字符及 Windows 保留设备名。
func SanitizeFileName(raw string) string {
	base := crossPlatformBaseName(raw)
	if base == "" {
		return "file"
	}

	var b strings.Builder
	b.Grow(len(base))
	for _, r := range base {
		if r < 0x20 || r == 0x7f {
			b.WriteByte('_')
			continue
		}
		switch r {
		case '<', '>', ':', '"', '/', '\\', '|', '?', '*':
			b.WriteByte('_')
		default:
			b.WriteRune(r)
		}
	}

	cleaned := strings.TrimSpace(b.String())
	cleaned = strings.TrimRight(cleaned, ". ")
	if cleaned == "" || cleaned == "." || cleaned == ".." {
		return "file"
	}

	stem := cleaned
	if dot := strings.IndexByte(cleaned, '.'); dot >= 0 {
		stem = cleaned[:dot]
	}
	if isWindowsReservedStem(stem) {
		cleaned = "_" + cleaned
	}
	return cleaned
}

func splitNameAndExt(name string) (stem, ext string) {
	if strings.HasPrefix(name, ".") && strings.Count(name, ".") == 1 {
		return name, ""
	}
	ext = filepath.Ext(name)
	if ext == "" {
		return name, ""
	}
	return strings.TrimSuffix(name, ext), ext
}

// UniqueSafeFileNames 对同一批次内的多个文件名执行清洗并按大小写不敏感规则自动消解重名冲突。
func UniqueSafeFileNames(rawNames []string) []string {
	out := make([]string, len(rawNames))
	used := make(map[string]struct{}, len(rawNames))
	for i, raw := range rawNames {
		safe := SanitizeFileName(raw)
		lower := strings.ToLower(safe)
		if _, exists := used[lower]; !exists {
			used[lower] = struct{}{}
			out[i] = safe
			continue
		}
		stem, ext := splitNameAndExt(safe)
		for seq := 2; ; seq++ {
			cand := fmt.Sprintf("%s (%d)%s", stem, seq, ext)
			candLower := strings.ToLower(cand)
			if _, exists := used[candLower]; !exists {
				used[candLower] = struct{}{}
				out[i] = cand
				break
			}
		}
	}
	return out
}

func FormatSyncedFileUTI(index int) string {
	return SyncedFileFormatPrefix + strconv.Itoa(index)
}

func IsSyncedFileFormatUTI(uti string) bool {
	return strings.HasPrefix(uti, SyncedFileFormatPrefix)
}

type syncedFilePreviewEnvelope struct {
	FileSync    bool             `json:"fileSync"`
	TotalBytes  int64            `json:"totalBytes"`
	SyncedFiles []SyncedFileMeta `json:"syncedFiles"`
}

func ParseSyncedFilesMeta(previewMetaJSON string) (files []SyncedFileMeta, totalBytes int64, ok bool) {
	if previewMetaJSON == "" || !strings.Contains(previewMetaJSON, `"fileSync"`) {
		return nil, 0, false
	}
	var env syncedFilePreviewEnvelope
	if err := json.Unmarshal([]byte(previewMetaJSON), &env); err != nil {
		return nil, 0, false
	}
	if !env.FileSync || len(env.SyncedFiles) == 0 {
		return nil, 0, false
	}
	var sum int64
	for i := range env.SyncedFiles {
		env.SyncedFiles[i].Name = SanitizeFileName(env.SyncedFiles[i].Name)
		if env.SyncedFiles[i].ByteSize > 0 {
			sum += env.SyncedFiles[i].ByteSize
		}
	}
	total := env.TotalBytes
	if total < sum {
		total = sum
	}
	return env.SyncedFiles, total, true
}

func HasSyncedFilesMeta(previewMetaJSON string) bool {
	_, _, ok := ParseSyncedFilesMeta(previewMetaJSON)
	return ok
}

type localStagedFilePreviewEnvelope struct {
	ContainerStaged  bool                  `json:"containerStaged"`
	LocalStagedFiles []LocalStagedFileMeta `json:"localStagedFiles"`
}

func ParseLocalStagedFilesMeta(previewMetaJSON string) (byIndex map[int]LocalStagedFileMeta, containerStaged bool) {
	if previewMetaJSON == "" ||
		(!strings.Contains(previewMetaJSON, `"localStagedFiles"`) && !strings.Contains(previewMetaJSON, `"containerStaged"`)) {
		return nil, false
	}
	var env localStagedFilePreviewEnvelope
	if err := json.Unmarshal([]byte(previewMetaJSON), &env); err != nil {
		return nil, false
	}
	if len(env.LocalStagedFiles) == 0 {
		return nil, env.ContainerStaged
	}
	out := make(map[int]LocalStagedFileMeta, len(env.LocalStagedFiles))
	for _, item := range env.LocalStagedFiles {
		if item.Index < 0 {
			continue
		}
		item.Name = SanitizeFileName(item.Name)
		out[item.Index] = item
	}
	return out, env.ContainerStaged || len(out) > 0
}

// HashSyncedFiles 基于文件名、字节大小与内容 SHA-256 生成跨平台一致的内容去重哈希。
func HashSyncedFiles(files []SyncedFileMeta) string {
	tokens := make([]string, 0, len(files))
	for _, f := range files {
		safeName := SanitizeFileName(f.Name)
		tokens = append(tokens, fmt.Sprintf("%s\x00%s\x00%d", safeName, strings.ToLower(f.SHA256), f.ByteSize))
	}
	sort.Strings(tokens)
	h := sha256.New()
	h.Write([]byte("synced-file:"))
	h.Write([]byte(strings.Join(tokens, "\n")))
	return hex.EncodeToString(h.Sum(nil))
}
