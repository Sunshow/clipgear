package model

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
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
