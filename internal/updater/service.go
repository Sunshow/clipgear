package updater

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"clipgear/internal/config"
	"clipgear/internal/history"
	"clipgear/pkg/model"
)

const (
	DefaultGitHubLatestAPIURL = "https://api.github.com/repos/" + model.GitHubRepoSlug + "/releases/latest"
	DefaultReleasesPageURL    = "https://github.com/" + model.GitHubRepoSlug + "/releases"
	defaultInitialCheckDelay  = 8 * time.Second
	defaultPeriodicInterval   = 6 * time.Hour
)

type Controller interface {
	GetStatus() model.UpdateStatus
	CheckForUpdates(ctx context.Context) (model.UpdateStatus, error)
	StartDownloadAndInstall() (model.UpdateStatus, error)
	CancelDownload() model.UpdateStatus
	OnConfigChanged()
	Start(ctx context.Context)
	Wait()
}

type Option func(*Service)

func WithAPIURL(apiURL string) Option {
	return func(s *Service) {
		if trimmed := strings.TrimSpace(apiURL); trimmed != "" {
			s.apiURL = trimmed
		}
	}
}

func WithCurrentVersion(ver string) Option {
	return func(s *Service) {
		if trimmed := NormalizeVersion(ver); trimmed != "" {
			s.currentVersion = trimmed
		}
	}
}

func WithTargetPlatform(goos, goarch string) Option {
	return func(s *Service) {
		if goos != "" {
			s.targetOS = goos
		}
		if goarch != "" {
			s.targetArch = goarch
		}
	}
}

func WithHTTPClient(client *http.Client) Option {
	return func(s *Service) {
		if client != nil {
			s.httpClient = client
		}
	}
}

func WithInstaller(inst Installer) Option {
	return func(s *Service) {
		if inst != nil {
			s.installer = inst
		}
	}
}

func WithSchedule(initialDelay, interval time.Duration) Option {
	return func(s *Service) {
		if initialDelay > 0 {
			s.initialDelay = initialDelay
		}
		if interval > 0 {
			s.periodicInterval = interval
		}
	}
}

type Service struct {
	updatesDir       string
	apiURL           string
	currentVersion   string
	targetOS         string
	targetArch       string
	cfgMgr           config.Manager
	httpClient       *http.Client
	installer        Installer
	emitter          history.EventEmitter
	triggerQuit      func()
	initialDelay     time.Duration
	periodicInterval time.Duration

	mu             sync.Mutex
	status         model.UpdateStatus
	latestAsset    *SelectedAsset
	checkDone      chan struct{}
	lastCheckErr   error
	downloadGen    uint64
	downloadCancel context.CancelFunc
	started        bool
	runCtx         context.Context
	runCancel      context.CancelFunc
	configWakeCh   chan struct{}
	wg             sync.WaitGroup
}

var _ Controller = (*Service)(nil)

func NewService(
	dataDir string,
	cfgMgr config.Manager,
	emitter history.EventEmitter,
	triggerQuit func(),
	opts ...Option,
) *Service {
	apiURL := DefaultGitHubLatestAPIURL
	if envURL := strings.TrimSpace(os.Getenv("CLIPGEAR_UPDATE_API_URL")); envURL != "" {
		apiURL = envURL
	}
	s := &Service{
		updatesDir:       filepath.Join(dataDir, "updates"),
		apiURL:           apiURL,
		currentVersion:   NormalizeVersion(model.Version),
		targetOS:         runtime.GOOS,
		targetArch:       runtime.GOARCH,
		cfgMgr:           cfgMgr,
		httpClient:       &http.Client{Timeout: 10 * time.Minute},
		installer:        NewDefaultInstaller(),
		emitter:          emitter,
		triggerQuit:      triggerQuit,
		initialDelay:     defaultInitialCheckDelay,
		periodicInterval: defaultPeriodicInterval,
		configWakeCh:     make(chan struct{}, 1),
	}
	for _, opt := range opts {
		opt(s)
	}
	if s.currentVersion == "" {
		s.currentVersion = "0.7.0"
	}
	s.status = model.UpdateStatus{
		State:          model.UpdateStateIdle,
		CurrentVersion: s.currentVersion,
		ReleaseURL:     DefaultReleasesPageURL,
		CanAutoInstall: s.installer.CanAutoInstall(),
	}
	return s
}

func (s *Service) emitStatusLocked() model.UpdateStatus {
	snap := s.status
	if s.emitter != nil {
		go s.emitter.Emit("update:status", snap)
	}
	return snap
}

func (s *Service) GetStatus() model.UpdateStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status
}

func (s *Service) OnConfigChanged() {
	select {
	case s.configWakeCh <- struct{}{}:
	default:
	}
}

func (s *Service) Start(ctx context.Context) {
	s.mu.Lock()
	if s.started {
		s.mu.Unlock()
		return
	}
	s.started = true
	s.runCtx, s.runCancel = context.WithCancel(ctx)
	runCtx := s.runCtx
	s.wg.Add(1)
	s.mu.Unlock()

	go func() {
		defer s.wg.Done()
		s.installer.CleanStaleArtifacts(s.updatesDir)
		s.autoCheckLoop(runCtx)
	}()
}

func (s *Service) Wait() {
	s.mu.Lock()
	cancel := s.runCancel
	dlCancel := s.downloadCancel
	s.mu.Unlock()

	if dlCancel != nil {
		dlCancel()
	}
	if cancel != nil {
		cancel()
	}
	s.wg.Wait()
}

func (s *Service) autoCheckLoop(ctx context.Context) {
	timer := time.NewTimer(s.initialDelay)
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-s.configWakeCh:
			if s.cfgMgr != nil && s.cfgMgr.Get().AutoCheckUpdates {
				s.mu.Lock()
				neverChecked := s.status.LastCheckedAt == 0 && s.status.State == model.UpdateStateIdle
				s.mu.Unlock()
				if neverChecked {
					checkCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
					_, _ = s.CheckForUpdates(checkCtx)
					cancel()
				}
			}
		case <-timer.C:
			if s.cfgMgr == nil || s.cfgMgr.Get().AutoCheckUpdates {
				checkCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
				_, _ = s.CheckForUpdates(checkCtx)
				cancel()
			}
			timer.Reset(s.periodicInterval)
		}
	}
}

func (s *Service) CheckForUpdates(ctx context.Context) (model.UpdateStatus, error) {
	s.mu.Lock()
	switch s.status.State {
	case model.UpdateStateDownloading, model.UpdateStateVerifying, model.UpdateStateInstalling:
		snap := s.status
		s.mu.Unlock()
		return snap, nil
	}
	if s.checkDone != nil {
		waitCh := s.checkDone
		s.mu.Unlock()
		select {
		case <-waitCh:
			s.mu.Lock()
			snap := s.status
			err := s.lastCheckErr
			s.mu.Unlock()
			return snap, err
		case <-ctx.Done():
			return s.GetStatus(), ctx.Err()
		}
	}

	doneCh := make(chan struct{})
	s.checkDone = doneCh
	s.lastCheckErr = nil
	s.status.State = model.UpdateStateChecking
	s.status.LastError = ""
	s.emitStatusLocked()
	s.mu.Unlock()

	checkCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()

	rel, err := FetchLatestRelease(checkCtx, s.httpClient, s.apiURL, s.currentVersion)

	s.mu.Lock()
	defer func() {
		s.checkDone = nil
		close(doneCh)
		s.mu.Unlock()
	}()

	nowMs := time.Now().UnixMilli()
	s.status.LastCheckedAt = nowMs
	s.status.CanAutoInstall = s.installer.CanAutoInstall()

	if err != nil {
		s.lastCheckErr = err
		s.status.State = model.UpdateStateError
		s.status.LastError = err.Error()
		snap := s.emitStatusLocked()
		return snap, err
	}

	if rel == nil || rel.Draft || strings.TrimSpace(rel.TagName) == "" {
		s.latestAsset = nil
		s.status.State = model.UpdateStateUpToDate
		s.status.LatestVersion = s.currentVersion
		s.status.LastError = ""
		snap := s.emitStatusLocked()
		return snap, nil
	}

	latestVer := NormalizeVersion(rel.TagName)
	releaseURL := strings.TrimSpace(rel.HTMLURL)
	if releaseURL == "" {
		releaseURL = DefaultReleasesPageURL
	}

	if !IsNewerVersion(s.currentVersion, latestVer) {
		s.latestAsset = nil
		s.status.State = model.UpdateStateUpToDate
		s.status.LatestVersion = latestVer
		s.status.ReleaseURL = releaseURL
		s.status.PublishedAt = rel.PublishedAt
		s.status.ReleaseNotes = strings.TrimSpace(rel.Body)
		s.status.AssetName = ""
		s.status.AssetSize = 0
		s.status.DownloadedBytes = 0
		s.status.TotalBytes = 0
		s.status.ProgressPercent = 0
		s.status.LastError = ""
		snap := s.emitStatusLocked()
		return snap, nil
	}

	selected, hasAsset := SelectReleaseAsset(
		rel.Assets,
		s.targetOS,
		s.targetArch,
		s.installer.PreferWindowsSetupInstaller(),
	)
	if hasAsset {
		s.latestAsset = &selected
		s.status.AssetName = selected.Asset.Name
		s.status.AssetSize = selected.Asset.Size
		s.status.CanAutoInstall = s.installer.CanAutoInstall()
	} else {
		s.latestAsset = nil
		s.status.AssetName = ""
		s.status.AssetSize = 0
		s.status.CanAutoInstall = false
	}

	s.status.State = model.UpdateStateAvailable
	s.status.LatestVersion = latestVer
	s.status.ReleaseNotes = strings.TrimSpace(rel.Body)
	s.status.ReleaseURL = releaseURL
	s.status.PublishedAt = rel.PublishedAt
	s.status.DownloadedBytes = 0
	s.status.TotalBytes = s.status.AssetSize
	s.status.ProgressPercent = 0
	s.status.LastError = ""
	snap := s.emitStatusLocked()
	return snap, nil
}

func (s *Service) StartDownloadAndInstall() (model.UpdateStatus, error) {
	s.mu.Lock()
	switch s.status.State {
	case model.UpdateStateDownloading, model.UpdateStateVerifying, model.UpdateStateInstalling:
		snap := s.status
		s.mu.Unlock()
		return snap, nil
	}
	if s.latestAsset == nil || s.status.LatestVersion == "" {
		s.mu.Unlock()
		return s.GetStatus(), errors.New("当前没有可下载的新版本安装包，请先检查更新")
	}
	if !s.installer.CanAutoInstall() {
		s.mu.Unlock()
		return s.GetStatus(), errors.New("当前运行环境不支持自动覆盖安装，请点击「前往发布页下载」手动安装")
	}

	parentCtx := context.Background()
	if s.runCtx != nil {
		parentCtx = s.runCtx
	}
	dlCtx, dlCancel := context.WithCancel(parentCtx)
	s.downloadGen++
	gen := s.downloadGen
	s.downloadCancel = dlCancel

	selected := *s.latestAsset
	s.status.State = model.UpdateStateDownloading
	s.status.DownloadedBytes = 0
	s.status.TotalBytes = selected.Asset.Size
	s.status.ProgressPercent = 0
	s.status.LastError = ""
	snap := s.emitStatusLocked()
	s.wg.Add(1)
	s.mu.Unlock()

	go func() {
		defer s.wg.Done()
		s.executeDownloadAndInstall(dlCtx, gen, selected)
	}()

	return snap, nil
}

func (s *Service) executeDownloadAndInstall(ctx context.Context, gen uint64, selected SelectedAsset) {
	defer func() {
		s.mu.Lock()
		if s.downloadGen == gen {
			s.downloadCancel = nil
		}
		s.mu.Unlock()
	}()

	expectedSHA, err := FetchExpectedChecksum(
		ctx,
		s.httpClient,
		selected.ChecksumsURL,
		selected.Asset.Name,
		s.currentVersion,
	)
	if err != nil {
		s.failOrCancelDownload(ctx, gen, err)
		return
	}

	destPath := filepath.Join(s.updatesDir, filepath.Base(selected.Asset.Name))
	err = DownloadAndVerifyAsset(
		ctx,
		s.httpClient,
		selected.Asset.BrowserDownloadURL,
		destPath,
		selected.Asset.Size,
		expectedSHA,
		s.currentVersion,
		func(downloaded, total int64) {
			s.mu.Lock()
			if s.downloadGen != gen || s.status.State != model.UpdateStateDownloading {
				s.mu.Unlock()
				return
			}
			s.status.DownloadedBytes = downloaded
			if total > 0 {
				s.status.TotalBytes = total
				pct := int((downloaded * 100) / total)
				if pct > 100 {
					pct = 100
				}
				s.status.ProgressPercent = pct
			}
			s.emitStatusLocked()
			s.mu.Unlock()
		},
	)
	if err != nil {
		s.failOrCancelDownload(ctx, gen, err)
		return
	}

	s.mu.Lock()
	if s.downloadGen != gen {
		s.mu.Unlock()
		return
	}
	if ctx.Err() != nil {
		s.status.State = model.UpdateStateAvailable
		s.status.DownloadedBytes = 0
		s.status.ProgressPercent = 0
		s.status.LastError = ""
		s.emitStatusLocked()
		s.mu.Unlock()
		_ = os.Remove(destPath)
		return
	}
	s.status.State = model.UpdateStateVerifying
	s.status.ProgressPercent = 100
	s.emitStatusLocked()
	s.mu.Unlock()

	s.mu.Lock()
	if s.downloadGen != gen {
		s.mu.Unlock()
		return
	}
	s.status.State = model.UpdateStateInstalling
	s.emitStatusLocked()
	s.mu.Unlock()

	if err := s.installer.InstallAndRestart(ctx, destPath, s.updatesDir, s.triggerQuit); err != nil {
		s.mu.Lock()
		if s.downloadGen != gen {
			s.mu.Unlock()
			return
		}
		_ = os.Remove(destPath)
		s.status.State = model.UpdateStateError
		s.status.LastError = fmt.Sprintf("安装更新失败: %v", err)
		s.emitStatusLocked()
		s.mu.Unlock()
	}
}

func (s *Service) failOrCancelDownload(ctx context.Context, gen uint64, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.downloadGen != gen {
		return
	}
	if ctx.Err() != nil || errors.Is(err, context.Canceled) {
		s.status.State = model.UpdateStateAvailable
		s.status.DownloadedBytes = 0
		s.status.ProgressPercent = 0
		s.status.LastError = ""
		s.emitStatusLocked()
		return
	}
	s.status.State = model.UpdateStateError
	s.status.LastError = err.Error()
	s.emitStatusLocked()
}

func (s *Service) CancelDownload() model.UpdateStatus {
	s.mu.Lock()
	s.downloadGen++
	dlCancel := s.downloadCancel
	s.downloadCancel = nil
	if s.status.State == model.UpdateStateDownloading {
		s.status.State = model.UpdateStateAvailable
		s.status.DownloadedBytes = 0
		s.status.ProgressPercent = 0
		s.status.LastError = ""
		snap := s.emitStatusLocked()
		s.mu.Unlock()
		if dlCancel != nil {
			dlCancel()
		}
		return snap
	}
	snap := s.status
	s.mu.Unlock()
	if dlCancel != nil {
		dlCancel()
	}
	return snap
}
