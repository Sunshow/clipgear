package updater

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	maxReleaseJSONBytes = 4 << 20   // 4 MiB
	maxChecksumsBytes   = 512 << 10 // 512 KiB
	maxPackageBytes     = 512 << 20 // 512 MiB
)

type ReleaseAsset struct {
	Name               string `json:"name"`
	BrowserDownloadURL string `json:"browser_download_url"`
	Size               int64  `json:"size"`
}

type GitHubRelease struct {
	TagName     string         `json:"tag_name"`
	Name        string         `json:"name"`
	Body        string         `json:"body"`
	HTMLURL     string         `json:"html_url"`
	Draft       bool           `json:"draft"`
	Prerelease  bool           `json:"prerelease"`
	PublishedAt string         `json:"published_at"`
	Assets      []ReleaseAsset `json:"assets"`
}

type SelectedAsset struct {
	Asset        ReleaseAsset
	ChecksumsURL string
}

func archLabelForGOARCH(goarch string) string {
	switch strings.ToLower(strings.TrimSpace(goarch)) {
	case "amd64", "x64", "x86_64":
		return "x64"
	case "arm64", "aarch64":
		return "arm64"
	default:
		return ""
	}
}

func matchesArchToken(lowerName, archLabel string) bool {
	switch archLabel {
	case "x64":
		return strings.Contains(lowerName, "_x64") || strings.Contains(lowerName, "_amd64") || strings.Contains(lowerName, "-x64") || strings.Contains(lowerName, "-amd64")
	case "arm64":
		return strings.Contains(lowerName, "_arm64") || strings.Contains(lowerName, "_aarch64") || strings.Contains(lowerName, "-arm64") || strings.Contains(lowerName, "-aarch64")
	default:
		return false
	}
}

// SelectReleaseAsset selects the appropriate release artifact and checksum manifest for the target OS/arch.
// On Windows, winPreferSetup=true prefers the NSIS _setup.exe installer (when Uninstall.exe is present),
// whereas winPreferSetup=false prefers the portable .zip archive for in-place executable replacement.
func SelectReleaseAsset(assets []ReleaseAsset, goos, goarch string, winPreferSetup bool) (SelectedAsset, bool) {
	archLabel := archLabelForGOARCH(goarch)
	if archLabel == "" {
		return SelectedAsset{}, false
	}

	var checksumsURL string
	var winChecksumFallback string
	var linuxChecksumFallback string
	for _, a := range assets {
		lower := strings.ToLower(strings.TrimSpace(a.Name))
		if lower == "checksums.txt" {
			checksumsURL = a.BrowserDownloadURL
		} else if lower == "checksums_windows.txt" {
			winChecksumFallback = a.BrowserDownloadURL
		} else if lower == "checksums_linux.txt" {
			linuxChecksumFallback = a.BrowserDownloadURL
		}
	}
	if checksumsURL == "" {
		switch goos {
		case "windows":
			checksumsURL = winChecksumFallback
		case "linux":
			checksumsURL = linuxChecksumFallback
		}
	}

	switch goos {
	case "darwin":
		for _, a := range assets {
			lower := strings.ToLower(strings.TrimSpace(a.Name))
			if strings.HasSuffix(lower, ".dmg") &&
				(strings.Contains(lower, "darwin") || strings.Contains(lower, "macos")) &&
				matchesArchToken(lower, archLabel) {
				return SelectedAsset{Asset: a, ChecksumsURL: checksumsURL}, true
			}
		}
	case "windows":
		var setupMatch *ReleaseAsset
		var zipMatch *ReleaseAsset
		for i := range assets {
			a := &assets[i]
			lower := strings.ToLower(strings.TrimSpace(a.Name))
			if !strings.Contains(lower, "windows") || !matchesArchToken(lower, archLabel) {
				continue
			}
			if strings.HasSuffix(lower, "_setup.exe") || strings.HasSuffix(lower, "-setup.exe") {
				if setupMatch == nil {
					setupMatch = a
				}
			} else if strings.HasSuffix(lower, ".zip") {
				if zipMatch == nil {
					zipMatch = a
				}
			}
		}
		if winPreferSetup {
			if setupMatch != nil {
				return SelectedAsset{Asset: *setupMatch, ChecksumsURL: checksumsURL}, true
			}
			if zipMatch != nil {
				return SelectedAsset{Asset: *zipMatch, ChecksumsURL: checksumsURL}, true
			}
		} else {
			if zipMatch != nil {
				return SelectedAsset{Asset: *zipMatch, ChecksumsURL: checksumsURL}, true
			}
			if setupMatch != nil {
				return SelectedAsset{Asset: *setupMatch, ChecksumsURL: checksumsURL}, true
			}
		}
	case "linux":
		var tarGzMatch *ReleaseAsset
		var appImageMatch *ReleaseAsset
		for i := range assets {
			a := &assets[i]
			lower := strings.ToLower(strings.TrimSpace(a.Name))
			if !strings.Contains(lower, "linux") || !matchesArchToken(lower, archLabel) {
				continue
			}
			if strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".tgz") {
				if tarGzMatch == nil {
					tarGzMatch = a
				}
			} else if strings.HasSuffix(lower, ".appimage") {
				if appImageMatch == nil {
					appImageMatch = a
				}
			}
		}
		if tarGzMatch != nil {
			return SelectedAsset{Asset: *tarGzMatch, ChecksumsURL: checksumsURL}, true
		}
		if appImageMatch != nil {
			return SelectedAsset{Asset: *appImageMatch, ChecksumsURL: checksumsURL}, true
		}
	}
	return SelectedAsset{}, false
}

// ParseChecksumsTxt parses sha256sum / shasum -a 256 output into map[baseFilename]hexSHA256.
func ParseChecksumsTxt(raw string) map[string]string {
	out := make(map[string]string)
	scanner := bufio.NewScanner(strings.NewReader(raw))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		hash := strings.ToLower(strings.TrimSpace(fields[0]))
		if len(hash) != 64 {
			continue
		}
		validHex := true
		for i := 0; i < len(hash); i++ {
			c := hash[i]
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
				validHex = false
				break
			}
		}
		if !validHex {
			continue
		}
		namePart := strings.TrimSpace(line[len(fields[0]):])
		namePart = strings.TrimPrefix(namePart, "*")
		namePart = strings.TrimSpace(namePart)
		base := filepath.Base(strings.ReplaceAll(namePart, `\`, `/`))
		if base != "" && base != "." && base != "/" {
			out[base] = hash
		}
	}
	return out
}

func isAllowedRemoteURL(rawURL string) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" {
		return fmt.Errorf("invalid URL %q", rawURL)
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return nil
	case "http":
		host := u.Hostname()
		if host == "localhost" || host == "127.0.0.1" || host == "::1" {
			return nil
		}
		if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
			return nil
		}
		return fmt.Errorf("insecure non-HTTPS update URL rejected: %s", rawURL)
	default:
		return fmt.Errorf("unsupported URL scheme %q", u.Scheme)
	}
}

func FetchLatestRelease(ctx context.Context, client *http.Client, apiURL, currentVersion string) (*GitHubRelease, error) {
	if err := isAllowedRemoteURL(apiURL); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "ClipGear/"+NormalizeVersion(currentVersion))

	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("连接更新服务器失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		// Repository has no published releases yet
		return nil, nil
	}
	if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests {
		return nil, fmt.Errorf("GitHub API 请求过于频繁 (HTTP %d)，请稍后再试", resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("获取版本信息失败 (HTTP %d)", resp.StatusCode)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxReleaseJSONBytes))
	if err != nil {
		return nil, fmt.Errorf("读取版本响应失败: %w", err)
	}
	var rel GitHubRelease
	if err := json.Unmarshal(body, &rel); err != nil {
		return nil, fmt.Errorf("解析版本信息失败: %w", err)
	}
	return &rel, nil
}

func FetchExpectedChecksum(ctx context.Context, client *http.Client, checksumsURL, assetName, currentVersion string) (string, error) {
	if strings.TrimSpace(checksumsURL) == "" {
		return "", nil
	}
	if err := isAllowedRemoteURL(checksumsURL); err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, checksumsURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "ClipGear/"+NormalizeVersion(currentVersion))

	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("下载校验清单失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("下载校验清单返回异常状态 (HTTP %d)", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxChecksumsBytes))
	if err != nil {
		return "", fmt.Errorf("读取校验清单失败: %w", err)
	}
	table := ParseChecksumsTxt(string(raw))
	return table[assetName], nil
}

func DownloadAndVerifyAsset(
	ctx context.Context,
	client *http.Client,
	downloadURL string,
	destPath string,
	expectedSize int64,
	expectedSHA256 string,
	currentVersion string,
	onProgress func(downloaded, total int64),
) error {
	if err := isAllowedRemoteURL(downloadURL); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return fmt.Errorf("创建更新缓存目录失败: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, downloadURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "ClipGear/"+NormalizeVersion(currentVersion))

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("下载更新包失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("下载更新包失败 (HTTP %d)", resp.StatusCode)
	}

	totalBytes := resp.ContentLength
	if totalBytes <= 0 && expectedSize > 0 {
		totalBytes = expectedSize
	}
	if totalBytes > maxPackageBytes {
		return fmt.Errorf("更新包体积异常 (%d 字节)", totalBytes)
	}

	outFile, err := os.CreateTemp(filepath.Dir(destPath), filepath.Base(destPath)+".part-*")
	if err != nil {
		return fmt.Errorf("创建临时更新文件失败: %w", err)
	}
	partPath := outFile.Name()

	cleanupPart := func() {
		_ = outFile.Close()
		_ = os.Remove(partPath)
	}

	hasher := sha256.New()
	buf := make([]byte, 64*1024)
	var downloaded int64
	lastReportAt := time.Time{}
	lastPct := -1

	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			downloaded += int64(n)
			if downloaded > maxPackageBytes {
				cleanupPart()
				return errors.New("更新包大小超出安全上限")
			}
			if _, wErr := outFile.Write(buf[:n]); wErr != nil {
				cleanupPart()
				return fmt.Errorf("写入更新文件失败: %w", wErr)
			}
			_, _ = hasher.Write(buf[:n])

			if onProgress != nil {
				pct := 0
				if totalBytes > 0 {
					pct = int((downloaded * 100) / totalBytes)
					if pct > 100 {
						pct = 100
					}
				}
				now := time.Now()
				if pct != lastPct || now.Sub(lastReportAt) >= 120*time.Millisecond {
					lastPct = pct
					lastReportAt = now
					onProgress(downloaded, totalBytes)
				}
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			cleanupPart()
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("下载更新包中断: %w", readErr)
		}
	}

	if err := outFile.Sync(); err != nil {
		cleanupPart()
		return fmt.Errorf("刷盘更新文件失败: %w", err)
	}
	if err := outFile.Close(); err != nil {
		_ = os.Remove(partPath)
		return fmt.Errorf("关闭更新文件失败: %w", err)
	}

	if expectedSHA256 != "" {
		actualSHA := hex.EncodeToString(hasher.Sum(nil))
		if !strings.EqualFold(actualSHA, expectedSHA256) {
			_ = os.Remove(partPath)
			return fmt.Errorf("更新包 SHA-256 校验不匹配 (期望 %s，实际 %s)", expectedSHA256, actualSHA)
		}
	}

	if ctx.Err() != nil {
		_ = os.Remove(partPath)
		return ctx.Err()
	}

	_ = os.Remove(destPath)
	if err := os.Rename(partPath, destPath); err != nil {
		_ = os.Remove(partPath)
		return fmt.Errorf("保存更新包失败: %w", err)
	}
	if onProgress != nil {
		onProgress(downloaded, downloaded)
	}
	return nil
}

// ExtractExeFromPortableZip extracts ClipGear.exe (or the single .exe entry) from a portable Windows .zip archive
// to destExePath, verifying standard MZ PE signature and guarding against zip-slip traversal.
func ExtractExeFromPortableZip(zipPath, destExePath string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("打开更新压缩包失败: %w", err)
	}
	defer zr.Close()

	var target *zip.File
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		base := strings.ToLower(filepath.Base(strings.ReplaceAll(f.Name, `\`, `/`)))
		if base == "clipgear.exe" {
			target = f
			break
		}
		if strings.HasSuffix(base, ".exe") && target == nil {
			target = f
		}
	}
	if target == nil {
		return errors.New("更新压缩包中未找到可执行文件 ClipGear.exe")
	}
	if target.UncompressedSize64 > maxPackageBytes {
		return errors.New("可执行文件体积超出安全上限")
	}

	rc, err := target.Open()
	if err != nil {
		return fmt.Errorf("读取压缩包内程序失败: %w", err)
	}
	defer rc.Close()

	if err := os.MkdirAll(filepath.Dir(destExePath), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(destExePath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return fmt.Errorf("创建新版本程序文件失败: %w", err)
	}

	header := make([]byte, 2)
	if _, err := io.ReadFull(rc, header); err != nil || !bytes.Equal(header, []byte("MZ")) {
		_ = out.Close()
		_ = os.Remove(destExePath)
		return errors.New("更新包中的可执行文件不是有效的 Windows PE 程序")
	}
	if _, err := out.Write(header); err != nil {
		_ = out.Close()
		_ = os.Remove(destExePath)
		return err
	}
	if _, err := io.Copy(out, io.LimitReader(rc, maxPackageBytes)); err != nil {
		_ = out.Close()
		_ = os.Remove(destExePath)
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		_ = os.Remove(destExePath)
		return err
	}
	return out.Close()
}

// ExtractBinaryFromLinuxTarGz extracts the `clipgear` ELF executable from a Linux .tar.gz archive
// to destBinPath, verifying the standard \x7fELF magic header and guarding against tar-slip traversal.
func ExtractBinaryFromLinuxTarGz(tarGzPath, destBinPath string) error {
	f, err := os.Open(tarGzPath)
	if err != nil {
		return fmt.Errorf("打开 Linux 更新包失败: %w", err)
	}
	defer f.Close()

	gzr, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("解压 Linux 更新包失败: %w", err)
	}
	defer gzr.Close()

	tr := tar.NewReader(gzr)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("读取 Linux 更新归档失败: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA {
			continue
		}
		base := strings.ToLower(filepath.Base(strings.ReplaceAll(hdr.Name, `\`, `/`)))
		if base != "clipgear" {
			continue
		}
		if hdr.Size <= 4 || hdr.Size > maxPackageBytes {
			return errors.New("Linux 更新包内可执行文件大小异常")
		}

		if err := os.MkdirAll(filepath.Dir(destBinPath), 0o755); err != nil {
			return err
		}
		out, err := os.OpenFile(destBinPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
		if err != nil {
			return fmt.Errorf("创建新版本可执行文件失败: %w", err)
		}

		elfMagic := make([]byte, 4)
		if _, err := io.ReadFull(tr, elfMagic); err != nil || !bytes.Equal(elfMagic, []byte{0x7f, 'E', 'L', 'F'}) {
			_ = out.Close()
			_ = os.Remove(destBinPath)
			return errors.New("更新包中的可执行文件不是有效的 Linux ELF 程序")
		}
		if _, err := out.Write(elfMagic); err != nil {
			_ = out.Close()
			_ = os.Remove(destBinPath)
			return err
		}
		if _, err := io.Copy(out, io.LimitReader(tr, maxPackageBytes)); err != nil {
			_ = out.Close()
			_ = os.Remove(destBinPath)
			return err
		}
		if err := out.Chmod(0o755); err != nil {
			_ = out.Close()
			_ = os.Remove(destBinPath)
			return err
		}
		if err := out.Sync(); err != nil {
			_ = out.Close()
			_ = os.Remove(destBinPath)
			return err
		}
		return out.Close()
	}
	return errors.New("Linux 更新归档中未找到可执行文件 clipgear")
}
