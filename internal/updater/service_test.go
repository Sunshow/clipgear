package updater_test

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"clipgear/internal/config"
	"clipgear/internal/updater"
	"clipgear/pkg/model"
)

type mockInstaller struct {
	mu          sync.Mutex
	canInstall  bool
	preferSetup bool
	installed   string
	installErr  error
}

func (m *mockInstaller) CanAutoInstall() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.canInstall
}

func (m *mockInstaller) PreferWindowsSetupInstaller() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.preferSetup
}

func (m *mockInstaller) CleanStaleArtifacts(_ string) {}

func (m *mockInstaller) InstallAndRestart(_ context.Context, packagePath string, _ string, triggerQuit func()) error {
	m.mu.Lock()
	err := m.installErr
	if err == nil {
		m.installed = packagePath
	}
	m.mu.Unlock()
	if err != nil {
		return err
	}
	if triggerQuit != nil {
		triggerQuit()
	}
	return nil
}

type statusRecorder struct {
	mu     sync.Mutex
	states []model.UpdateStatus
}

func (r *statusRecorder) Emit(name string, payload any) {
	if name != "update:status" {
		return
	}
	st, ok := payload.(model.UpdateStatus)
	if !ok {
		return
	}
	r.mu.Lock()
	r.states = append(r.states, st)
	r.mu.Unlock()
}

func TestCompareSemverAndIsNewerVersion(t *testing.T) {
	cases := []struct {
		cur   string
		cand  string
		newer bool
	}{
		{"0.1.1", "0.1.2", true},
		{"v0.1.1", "v0.2.0", true},
		{"0.1.2-rc.1", "0.1.2", true},
		{"0.1.2-dev", "0.1.2-rc.1", true},
		{"0.1.2", "0.1.2", false},
		{"0.2.0", "0.1.9", false},
		{"0.2.0", "0.2.0-rc.1", false},
		{"1.9.0", "1.10.0", true},
		{"invalid", "0.2.0", false},
		{"0.1.1", "invalid", false},
	}
	for _, tc := range cases {
		if got := updater.IsNewerVersion(tc.cur, tc.cand); got != tc.newer {
			t.Fatalf("IsNewerVersion(%q, %q) = %v, want %v", tc.cur, tc.cand, got, tc.newer)
		}
	}
}

func TestSelectReleaseAsset_ChecksumsAndPathHelpers(t *testing.T) {
	assets := []updater.ReleaseAsset{
		{Name: "ClipGear_0.2.0_darwin_arm64.dmg", BrowserDownloadURL: "https://example.com/mac-arm64.dmg", Size: 100},
		{Name: "ClipGear_0.2.0_darwin_x64.dmg", BrowserDownloadURL: "https://example.com/mac-x64.dmg", Size: 110},
		{Name: "ClipGear_0.2.0_windows_x64_setup.exe", BrowserDownloadURL: "https://example.com/win-x64-setup.exe", Size: 200},
		{Name: "ClipGear_0.2.0_windows_x64.zip", BrowserDownloadURL: "https://example.com/win-x64.zip", Size: 210},
		{Name: "ClipGear_0.2.0_windows_arm64_setup.exe", BrowserDownloadURL: "https://example.com/win-arm64-setup.exe", Size: 220},
		{Name: "ClipGear_0.2.0_windows_arm64.zip", BrowserDownloadURL: "https://example.com/win-arm64.zip", Size: 230},
		{Name: "ClipGear_0.2.0_linux_x64.tar.gz", BrowserDownloadURL: "https://example.com/linux-x64.tar.gz", Size: 180},
		{Name: "ClipGear_0.2.0_linux_arm64.tar.gz", BrowserDownloadURL: "https://example.com/linux-arm64.tar.gz", Size: 175},
		{Name: "checksums.txt", BrowserDownloadURL: "https://example.com/checksums.txt", Size: 50},
	}

	macArm, ok := updater.SelectReleaseAsset(assets, "darwin", "arm64", false)
	if !ok || macArm.Asset.Name != "ClipGear_0.2.0_darwin_arm64.dmg" || macArm.ChecksumsURL == "" {
		t.Fatalf("unexpected darwin/arm64 selection: ok=%v %+v", ok, macArm)
	}
	macX64, ok := updater.SelectReleaseAsset(assets, "darwin", "amd64", false)
	if !ok || macX64.Asset.Name != "ClipGear_0.2.0_darwin_x64.dmg" {
		t.Fatalf("unexpected darwin/amd64 selection: ok=%v %+v", ok, macX64)
	}
	winPortable, ok := updater.SelectReleaseAsset(assets, "windows", "amd64", false)
	if !ok || winPortable.Asset.Name != "ClipGear_0.2.0_windows_x64.zip" {
		t.Fatalf("expected portable .zip when winPreferSetup=false, got %+v", winPortable)
	}
	winSetup, ok := updater.SelectReleaseAsset(assets, "windows", "amd64", true)
	if !ok || winSetup.Asset.Name != "ClipGear_0.2.0_windows_x64_setup.exe" {
		t.Fatalf("expected _setup.exe when winPreferSetup=true, got %+v", winSetup)
	}
	winArmSetup, ok := updater.SelectReleaseAsset(assets, "windows", "arm64", true)
	if !ok || winArmSetup.Asset.Name != "ClipGear_0.2.0_windows_arm64_setup.exe" {
		t.Fatalf("expected arm64 _setup.exe, got %+v", winArmSetup)
	}
	linuxX64, ok := updater.SelectReleaseAsset(assets, "linux", "amd64", false)
	if !ok || linuxX64.Asset.Name != "ClipGear_0.2.0_linux_x64.tar.gz" || linuxX64.ChecksumsURL == "" {
		t.Fatalf("expected linux x64 .tar.gz, got ok=%v %+v", ok, linuxX64)
	}
	linuxArm, ok := updater.SelectReleaseAsset(assets, "linux", "arm64", false)
	if !ok || linuxArm.Asset.Name != "ClipGear_0.2.0_linux_arm64.tar.gz" {
		t.Fatalf("expected linux arm64 .tar.gz, got ok=%v %+v", ok, linuxArm)
	}

	// Verify ExtractBinaryFromLinuxTarGz validates ELF magic header
	tarDir := t.TempDir()
	validTar := filepath.Join(tarDir, "valid_linux.tar.gz")
	elfPayload := append([]byte{0x7f, 'E', 'L', 'F'}, []byte("fake-elf-body")...)
	writeTestLinuxTarGz(t, validTar, "ClipGear/clipgear", elfPayload)
	extractedBin := filepath.Join(tarDir, "out", "clipgear")
	if err := updater.ExtractBinaryFromLinuxTarGz(validTar, extractedBin); err != nil {
		t.Fatalf("ExtractBinaryFromLinuxTarGz(valid): %v", err)
	}
	gotELF, err := os.ReadFile(extractedBin)
	if err != nil || !bytes.Equal(gotELF, elfPayload) {
		t.Fatalf("extracted ELF mismatch: err=%v got=%x", err, gotELF)
	}

	badTar := filepath.Join(tarDir, "bad_linux.tar.gz")
	writeTestLinuxTarGz(t, badTar, "clipgear", []byte("#!/bin/sh\necho not-elf\n"))
	if err := updater.ExtractBinaryFromLinuxTarGz(badTar, filepath.Join(tarDir, "bad_out")); err == nil {
		t.Fatal("expected ExtractBinaryFromLinuxTarGz to reject non-ELF binary")
	}

	sumA := strings.Repeat("a", 64)
	sumB := strings.Repeat("b", 64)
	parsed := updater.ParseChecksumsTxt(fmt.Sprintf("%s  ClipGear_0.2.0_darwin_arm64.dmg\n%s *dist/ClipGear_0.2.0_windows_x64.zip\n", sumA, sumB))
	if parsed["ClipGear_0.2.0_darwin_arm64.dmg"] != sumA || parsed["ClipGear_0.2.0_windows_x64.zip"] != sumB {
		t.Fatalf("unexpected parsed checksums: %+v", parsed)
	}

	bundle, ok := updater.ResolveMacAppBundleFromExePath(filepath.Join("/Applications", "ClipGear.app", "Contents", "MacOS", "clipgear"))
	if !ok || filepath.Base(bundle) != "ClipGear.app" {
		t.Fatalf("ResolveMacAppBundleFromExePath failed: ok=%v bundle=%q", ok, bundle)
	}
	if _, ok := updater.ResolveMacAppBundleFromExePath("/usr/local/bin/clipgear"); ok {
		t.Fatal("expected non-.app binary to return ok=false")
	}

	tmpDir := t.TempDir()
	fakeExe := filepath.Join(tmpDir, "ClipGear.exe")
	_ = os.WriteFile(fakeExe, []byte("MZ"), 0o755)
	if updater.IsWindowsSetupInstall(fakeExe) {
		t.Fatal("expected portable directory without Uninstall.exe to return false")
	}
	_ = os.WriteFile(filepath.Join(tmpDir, "Uninstall.exe"), []byte("MZ"), 0o755)
	if !updater.IsWindowsSetupInstall(fakeExe) {
		t.Fatal("expected directory with Uninstall.exe to return true")
	}
}

func writeTestLinuxTarGz(t *testing.T, outPath string, entryName string, payload []byte) {
	t.Helper()
	var buf bytes.Buffer
	gzw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gzw)
	if err := tw.WriteHeader(&tar.Header{
		Name: entryName,
		Mode: 0o755,
		Size: int64(len(payload)),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(payload); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gzw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outPath, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func buildTestPortableZip(t *testing.T, exePayload []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("ClipGear.exe")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(exePayload); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestExtractExeFromPortableZip(t *testing.T) {
	tmp := t.TempDir()
	validZip := filepath.Join(tmp, "valid.zip")
	payload := append([]byte("MZ"), bytes.Repeat([]byte{0x90}, 256)...)
	if err := os.WriteFile(validZip, buildTestPortableZip(t, payload), 0o644); err != nil {
		t.Fatal(err)
	}

	outExe := filepath.Join(tmp, "out", "ClipGear.exe")
	if err := updater.ExtractExeFromPortableZip(validZip, outExe); err != nil {
		t.Fatalf("ExtractExeFromPortableZip() error = %v", err)
	}
	got, err := os.ReadFile(outExe)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("extracted exe mismatch: len=%d err=%v", len(got), err)
	}

	// Reject corrupted non-MZ binary inside zip
	badZip := filepath.Join(tmp, "bad.zip")
	if err := os.WriteFile(badZip, buildTestPortableZip(t, []byte("NOT_A_PE_BINARY")), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := updater.ExtractExeFromPortableZip(badZip, filepath.Join(tmp, "bad.exe")); err == nil {
		t.Fatal("expected error extracting non-PE payload")
	}
}

func TestUpdaterService_EndToEndCheckVerifyInstallMismatchCancelAndAutoSchedule(t *testing.T) {
	pkgPayload := append([]byte("MZ"), bytes.Repeat([]byte("clipgear-v0.2.0-bin"), 512)...)
	pkgSHA := sha256.Sum256(pkgPayload)
	validSumHex := hex.EncodeToString(pkgSHA[:])

	var tamperChecksum atomic.Bool
	var stallDownload atomic.Bool
	stallReleaseCh := make(chan struct{})
	var apiHits atomic.Int32

	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases/latest":
			apiHits.Add(1)
			rel := updater.GitHubRelease{
				TagName:     "v0.2.0",
				Name:        "ClipGear v0.2.0",
				Body:        "- 新增自动版本检测与一键升级",
				HTMLURL:     "https://github.com/Sunshow/clipgear/releases/tag/v0.2.0",
				PublishedAt: "2026-12-01T08:00:00Z",
				Assets: []updater.ReleaseAsset{
					{
						Name:               "ClipGear_0.2.0_windows_x64_setup.exe",
						BrowserDownloadURL: srvURL + "/download/ClipGear_0.2.0_windows_x64_setup.exe",
						Size:               int64(len(pkgPayload)),
					},
					{
						Name:               "checksums.txt",
						BrowserDownloadURL: srvURL + "/download/checksums.txt",
						Size:               128,
					},
				},
			}
			_ = json.NewEncoder(w).Encode(rel)

		case "/download/checksums.txt":
			sum := validSumHex
			if tamperChecksum.Load() {
				sum = strings.Repeat("0", 64)
			}
			_, _ = fmt.Fprintf(w, "%s  ClipGear_0.2.0_windows_x64_setup.exe\n", sum)

		case "/download/ClipGear_0.2.0_windows_x64_setup.exe":
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(pkgPayload)))
			if stallDownload.Load() {
				_, _ = w.Write(pkgPayload[:64])
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
				select {
				case <-r.Context().Done():
					return
				case <-stallReleaseCh:
				}
			}
			_, _ = w.Write(pkgPayload)

		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	defer close(stallReleaseCh)
	srvURL = srv.URL

	tmp := t.TempDir()
	cfgMgr, err := config.NewFileManager(filepath.Join(tmp, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	inst := &mockInstaller{canInstall: true, preferSetup: true}
	rec := &statusRecorder{}
	var quitCalled atomic.Bool

	svc := updater.NewService(
		tmp,
		cfgMgr,
		rec,
		func() { quitCalled.Store(true) },
		updater.WithAPIURL(srv.URL+"/releases/latest"),
		updater.WithCurrentVersion("0.1.1"),
		updater.WithTargetPlatform("windows", "amd64"),
		updater.WithInstaller(inst),
		updater.WithSchedule(40*time.Millisecond, 5*time.Second),
	)

	ctx, cancel := context.WithCancel(context.Background())
	defer func() {
		cancel()
		svc.Wait()
	}()
	svc.Start(ctx)

	// 1. Background auto-check detects v0.2.0 automatically
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if st := svc.GetStatus(); st.State == model.UpdateStateAvailable {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	st := svc.GetStatus()
	if st.State != model.UpdateStateAvailable || st.LatestVersion != "0.2.0" || st.AssetName != "ClipGear_0.2.0_windows_x64_setup.exe" || !st.CanAutoInstall {
		t.Fatalf("unexpected status after auto-check: %+v", st)
	}

	// 2. Tampered SHA-256 checksum must be rejected before installation
	tamperChecksum.Store(true)
	if _, err := svc.StartDownloadAndInstall(); err != nil {
		t.Fatalf("StartDownloadAndInstall() error = %v", err)
	}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cur := svc.GetStatus(); cur.State == model.UpdateStateError {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	errSt := svc.GetStatus()
	if errSt.State != model.UpdateStateError || quitCalled.Load() {
		t.Fatalf("expected SHA-256 mismatch error without quit, got %+v", errSt)
	}

	// 3. Stalled download supports clean user cancellation back to UpdateStateAvailable
	tamperChecksum.Store(false)
	stallDownload.Store(true)
	if _, err := svc.CheckForUpdates(ctx); err != nil {
		t.Fatalf("CheckForUpdates() error = %v", err)
	}
	if _, err := svc.StartDownloadAndInstall(); err != nil {
		t.Fatalf("StartDownloadAndInstall(stall) error = %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	canceledSt := svc.CancelDownload()
	if canceledSt.State != model.UpdateStateAvailable {
		t.Fatalf("expected UpdateStateAvailable after CancelDownload, got %+v", canceledSt)
	}

	// 4. Valid SHA-256 download completes, invokes Installer, and triggers app quit for restart
	stallDownload.Store(false)
	if _, err := svc.StartDownloadAndInstall(); err != nil {
		t.Fatalf("StartDownloadAndInstall(valid) error = %v", err)
	}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if quitCalled.Load() {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !quitCalled.Load() {
		t.Fatalf("expected installer to complete and triggerQuit, final status = %+v", svc.GetStatus())
	}
	inst.mu.Lock()
	installedPath := inst.installed
	inst.mu.Unlock()
	if filepath.Base(installedPath) != "ClipGear_0.2.0_windows_x64_setup.exe" {
		t.Fatalf("unexpected installed path %q", installedPath)
	}
}
