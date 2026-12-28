package history

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"

	"clipgear/internal/blob"
	"clipgear/internal/capture"
	"clipgear/internal/config"
	"clipgear/internal/platform"
	"clipgear/internal/store"
	"clipgear/pkg/model"
)

type EventEmitter interface {
	Emit(eventName string, payload any)
}

type Service interface {
	capture.IngestSink
	ListItems(ctx context.Context, q model.ListQuery) (*model.ListResult, error)
	LocateItem(ctx context.Context, id string, windowSize int) (*model.LocateResult, error)
	GetItemDetail(ctx context.Context, id string) (*model.ClipItemDetail, error)
	UpdateItemText(ctx context.Context, id string, newText string) (*model.ClipItemDetail, error)
	EnsureItemBlobs(ctx context.Context, id string, mode model.PasteMode) error
	PasteItem(ctx context.Context, id string, mode model.PasteMode) error
	PasteItems(ctx context.Context, ids []string, mode model.PasteMode) error
	PrepareSaveAs(ctx context.Context, id string) (*model.SaveAsPlan, error)
	SaveItemToPath(ctx context.Context, id string, destPath string) (string, error)
	ResolveItemFilePaths(ctx context.Context, id string, fileIndex int) ([]string, error)
	SetPinned(ctx context.Context, id string, pinned bool) error
	SetFavorite(ctx context.Context, id string, favorite bool) error
	UpdateItemNote(ctx context.Context, id string, note string) (*model.ClipItemDetail, error)
	DeleteItem(ctx context.Context, id string) error
	DeleteItems(ctx context.Context, ids []string) error
	ClearUnprotectedHistory(ctx context.Context) (int64, error)

	ListCollections(ctx context.Context) ([]model.Collection, error)
	CreateCollection(ctx context.Context, name string) (*model.Collection, error)
	RenameCollection(ctx context.Context, id, name string) error
	DeleteCollection(ctx context.Context, id string) error
	SetItemCollections(ctx context.Context, itemID string, collectionIDs []string) error

	ListPhraseGroups(ctx context.Context) ([]model.PhraseGroup, error)
	CreatePhraseGroup(ctx context.Context, name string) (*model.PhraseGroup, error)
	RenamePhraseGroup(ctx context.Context, id, name string) error
	ReorderPhraseGroups(ctx context.Context, orderedIDs []string) error
	DeletePhraseGroup(ctx context.Context, id string) error
	UpsertPhraseSlot(ctx context.Context, groupID string, slotNum int, title, content string, observed ...model.PhraseSlot) (*model.PhraseSlot, error)
	ClearPhraseSlot(ctx context.Context, groupID string, slotNum int) error
	SwapPhraseSlots(ctx context.Context, groupID string, slotA, slotB int) error
	SaveClipItemToPhraseSlot(ctx context.Context, itemID string, groupID string, slotNum int, title string, observed ...model.PhraseSlot) (*model.PhraseSlot, error)
	PastePhrase(ctx context.Context, groupID string, slotNum int, autoSubmit bool) error

	ListScratchNotes(ctx context.Context) ([]model.ScratchNote, error)
	CreateScratchNote(ctx context.Context, title, content string) (*model.ScratchNote, error)
	UpdateScratchNote(ctx context.Context, id, title, content string) (*model.ScratchNote, error)
	ReorderScratchNotes(ctx context.Context, orderedIDs []string) error
	DeleteScratchNote(ctx context.Context, id string) error
	CopyScratchText(ctx context.Context, text string) error

	GetStorageStats(ctx context.Context) (*model.StorageStats, error)
	ListRecentSourceApps(ctx context.Context) ([]model.SourceAppSummary, error)
	RunMaintenanceNow(ctx context.Context) error
	RunBenchmark(ctx context.Context, count int) (*model.BenchmarkReport, error)
	ClearBenchmarkData(ctx context.Context) (int64, error)
}

var _ Service = (*DefaultService)(nil)

type thumbJob struct {
	itemID   string
	blobHash string
	metaMap  map[string]any
}

type DefaultService struct {
	cfgMgr              config.Manager
	store               store.Store
	blobs               blob.Manager
	clipboard           platform.ClipboardProvider
	appDetect           platform.AppDetector
	win                 platform.WindowIntegration
	events              EventEmitter
	phraseRestoreDelay  time.Duration
	multiPasteStepDelay time.Duration
	pasteMu             sync.Mutex
	pendingPhrase       *phraseRestore
	blobMu              sync.RWMutex
	bgWg                sync.WaitGroup
	thumbCh             chan thumbJob
	iconInFlight        sync.Map
}

func NewService(
	cfgMgr config.Manager,
	st store.Store,
	blobs blob.Manager,
	clipboard platform.ClipboardProvider,
	appDetect platform.AppDetector,
	win platform.WindowIntegration,
	events EventEmitter,
) *DefaultService {
	return &DefaultService{
		cfgMgr:              cfgMgr,
		store:               st,
		blobs:               blobs,
		clipboard:           clipboard,
		appDetect:           appDetect,
		win:                 win,
		events:              events,
		phraseRestoreDelay:  1800 * time.Millisecond,
		multiPasteStepDelay: 120 * time.Millisecond,
		thumbCh:             make(chan thumbJob, 64),
	}
}

func (s *DefaultService) emitChanged(reason, itemID string) {
	if s.events != nil {
		s.events.Emit("clip:changed", map[string]any{
			"reason": reason,
			"itemId": itemID,
		})
	}
}

func (s *DefaultService) makeFormatRecord(uti string, data []byte) (store.FormatRecord, error) {
	if len(data) <= model.InlineFormatMaxBytes {
		inline := data
		if inline == nil {
			inline = []byte{}
		}
		return store.FormatRecord{
			UTIType:    uti,
			ByteSize:   int64(len(data)),
			InlineData: inline,
		}, nil
	}
	hash, sz, err := s.blobs.PutBytes(data)
	if err != nil {
		return store.FormatRecord{}, err
	}
	return store.FormatRecord{
		UTIType:  uti,
		ByteSize: sz,
		BlobHash: hash,
	}, nil
}

func hashFileSHA256(path string) (string, error) {
	if path == "" {
		return "", os.ErrNotExist
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	if len(data) == 0 {
		return "", errors.New("empty file")
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

func (s *DefaultService) readFormatBytes(ctx context.Context, f store.FormatRecord) ([]byte, error) {
	if f.BlobHash != "" {
		return s.blobs.GetBytesContext(ctx, f.BlobHash)
	}
	return f.InlineData, nil
}

func hasRasterImageMagic(b []byte) bool {
	if len(b) >= 8 && bytes.Equal(b[:8], []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}) {
		return true
	}
	if len(b) >= 3 && b[0] == 0xff && b[1] == 0xd8 && b[2] == 0xff {
		return true
	}
	if len(b) >= 6 && (bytes.Equal(b[:6], []byte("GIF87a")) || bytes.Equal(b[:6], []byte("GIF89a"))) {
		return true
	}
	if len(b) >= 12 && bytes.Equal(b[:4], []byte("RIFF")) && bytes.Equal(b[8:12], []byte("WEBP")) {
		return true
	}
	if len(b) >= 14 && b[0] == 'B' && b[1] == 'M' {
		return true
	}
	if len(b) >= 4 && ((b[0] == 'I' && b[1] == 'I' && b[2] == 0x2a && b[3] == 0x00) ||
		(b[0] == 'M' && b[1] == 'M' && b[2] == 0x00 && b[3] == 0x2a)) {
		return true
	}
	return false
}

func isValidRasterImageBytes(b []byte) bool {
	if !hasRasterImageMagic(b) {
		return false
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(b))
	return err == nil && cfg.Width > 0 && cfg.Height > 0
}

func lookupStagedSource(staged map[string]string, origPath string) (string, bool) {
	if len(staged) == 0 || origPath == "" {
		return "", false
	}
	if s, ok := staged[origPath]; ok && s != "" {
		return s, true
	}
	clean := filepath.Clean(strings.TrimSpace(origPath))
	if s, ok := staged[clean]; ok && s != "" {
		return s, true
	}
	return "", false
}

func (s *DefaultService) Ingest(ctx context.Context, p capture.IngestPayload) error {
	defer platform.CleanupStagedFiles(p.StagedFiles)

	id, err := model.NewID()
	if err != nil {
		return err
	}
	cfg := s.cfgMgr.Get()
	nowMs := time.Now().UnixMilli()

	plainText := p.PlainText
	metaMap := make(map[string]any, len(p.PreviewMeta))
	for k, v := range p.PreviewMeta {
		metaMap[k] = v
	}

	var normFiles []string
	var ingestReadPaths []string
	var hasPreStaged []bool
	var hasAnyContainerOrStaged bool
	var localStagedMetas []model.LocalStagedFileMeta
	var rawFileJSON []byte
	var fileDataList [][]byte
	var fileStatInfos []fileStatInfo
	var statTotalBytes int64
	var readSyncedFilesOK bool
	var wasPromotedFromTempImage bool
	var isTransientGeneratedSingleFile bool
	var singleFileRawSHA256 string

	if p.PrimaryType == model.TypeFile {
		filtered := make([]string, 0, len(p.FileURLs))
		for _, rawPath := range p.FileURLs {
			if model.IsVirtualPlaceholderFilePath(rawPath) {
				continue
			}
			filtered = append(filtered, rawPath)
		}
		normFiles = model.NormalizeFilePaths(filtered)
		if len(normFiles) == 0 {
			return nil
		}

		ingestReadPaths = make([]string, len(normFiles))
		hasPreStaged = make([]bool, len(normFiles))
		for i, fp := range normFiles {
			if stagedSrc, ok := lookupStagedSource(p.StagedFiles, fp); ok {
				ingestReadPaths[i] = stagedSrc
				hasPreStaged[i] = true
				hasAnyContainerOrStaged = true
			} else {
				ingestReadPaths[i] = fp
				if model.IsExternalAppContainerPath(fp) {
					hasAnyContainerOrStaged = true
				}
			}
		}

		fileStatInfos = make([]fileStatInfo, len(normFiles))
		var statWg sync.WaitGroup
		for idx, readTarget := range ingestReadPaths {
			statWg.Add(1)
			go func(i int, target string) {
				defer statWg.Done()
				fileStatInfos[i] = lstatFileWithTimeout(target, 200*time.Millisecond)
			}(idx, readTarget)
		}
		statWg.Wait()

		// 非文件管理器下复制单个位于临时缓存目录（或命中自动生成临时命名如 `<微秒时间戳>_<UUID>`）的文件时：
		// 若文件头与图像解码确认为有效栅格图片（例如远控软件、通用剪贴板或聊天工具把截图落盘中转为临时文件），
		// 自动归一升级为 TypeImage，避免误当成普通文件重复上传云端。
		if len(normFiles) == 1 &&
			!model.IsFileManagerApp(p.SourceApp.BundleID, p.SourceApp.Name) &&
			model.IsTemporaryClipboardFilePath(normFiles[0]) &&
			fileStatInfos[0].exists && !fileStatInfos[0].isDir && fileStatInfos[0].isRegular && fileStatInfos[0].size > 0 {
			isTransientGeneratedSingleFile = model.IsTransientGeneratedFileName(normFiles[0])
			maxImgBytes := int64(cfg.MaxBlobSizeMB) * 1024 * 1024
			if maxImgBytes <= 0 {
				maxImgBytes = 50 * 1024 * 1024
			}
			if fileStatInfos[0].size <= maxImgBytes {
				candList, _, readErr := readRegularFilesWithinLimit(ingestReadPaths[:1], maxImgBytes)
				if readErr == nil && len(candList) == 1 {
					if isValidRasterImageBytes(candList[0]) {
						p.PrimaryType = model.TypeImage
						p.RawImageBytes = candList[0]
						plainText = ""
						metaMap = map[string]any{}
						wasPromotedFromTempImage = true
					} else if isTransientGeneratedSingleFile {
						sum := sha256.Sum256(candList[0])
						singleFileRawSHA256 = hex.EncodeToString(sum[:])
					}
				} else if errors.Is(readErr, os.ErrPermission) {
					slog.Warn("cannot read temporary clipboard image file due to permission restriction",
						"sourceApp", p.SourceApp.BundleID, "path", normFiles[0], "err", readErr)
				}
			}
		}
	}

	if p.PrimaryType == model.TypeFile {
		if plainText == "" {
			plainText = strings.Join(normFiles, "\n")
		}
		metaMap["count"] = len(normFiles)
		if _, ok := metaMap["firstName"]; !ok {
			metaMap["firstName"] = filepath.Base(normFiles[0])
		}
		if _, ok := metaMap["firstPath"]; !ok {
			metaMap["firstPath"] = normFiles[0]
		}
		metaMap["isDir"] = fileStatInfos[0].isDir
		if hasAnyContainerOrStaged {
			metaMap["containerStaged"] = true
		}

		allRegular := true
		for _, info := range fileStatInfos {
			if !info.exists || info.isDir || !info.isRegular {
				allRegular = false
			} else if info.size > 0 {
				statTotalBytes += info.size
			}
		}
		if statTotalBytes > 0 {
			metaMap["totalBytes"] = statTotalBytes
		}

		if cfg.SyncFilesEnabled && allRegular && cfg.MaxFileSyncSizeMB > 0 {
			maxSyncBytes := int64(cfg.MaxFileSyncSizeMB) * 1024 * 1024
			if statTotalBytes <= maxSyncBytes {
				var actualTotal int64
				var readErr error
				fileDataList, actualTotal, readErr = readRegularFilesWithinLimit(ingestReadPaths, maxSyncBytes)
				if readErr == nil {
					readSyncedFilesOK = true
					statTotalBytes = actualTotal
				}
			}
		}

		// 当文件来自外部应用沙盒容器（如微信 / QQ / Telegram）且未走云同步（如关闭文件同步或超过单次同步体积上限）时，
		// 仍将安全作用域内提取的本地副本接管至 staged_files/<itemID>/，保证本机粘贴、打开与另存为完全可用且不消耗云端配额。
		if !readSyncedFilesOK && hasAnyContainerOrStaged {
			rawNames := make([]string, len(normFiles))
			for i, fp := range normFiles {
				rawNames[i] = filepath.Base(fp)
			}
			safeNames := model.UniqueSafeFileNames(rawNames)
			for i, fp := range normFiles {
				if (hasPreStaged[i] || model.IsExternalAppContainerPath(fp)) &&
					fileStatInfos[i].exists && !fileStatInfos[i].isDir && fileStatInfos[i].isRegular {
					localStagedMetas = append(localStagedMetas, model.LocalStagedFileMeta{
						Index:     i,
						Name:      safeNames[i],
						ByteSize:  fileStatInfos[i].size,
						ModTimeMs: fileStatInfos[i].modTimeMs,
					})
				}
			}
			if len(localStagedMetas) > 0 {
				metaMap["localStagedFiles"] = localStagedMetas
			}
		}

		rawFileJSON, err = json.Marshal(normFiles)
		if err != nil {
			return err
		}
	}

	var savedID string
	needsThumb := false
	storeFailed := false
	suppressedEcho := false
	echoSup, _ := s.store.(store.ClipboardEchoSuppressor)

	err = func() error {
		s.blobMu.RLock()
		defer s.blobMu.RUnlock()

		var contentHash string
		var byteSize int64
		var formats []store.FormatRecord
		var echoCheckKeys []string
		var transientRecordKeys []string

		switch p.PrimaryType {
		case model.TypeImage:
			imgMeta, imgErr := s.blobs.SaveNormalizedImage(p.RawImageBytes)
			if imgErr != nil {
				return fmt.Errorf("normalize image: %w", imgErr)
			}
			echoCheckKeys = append(echoCheckKeys, "relay:"+imgMeta.ContentHash, "relay:blob:"+imgMeta.BlobHash)
			if wasPromotedFromTempImage {
				echoCheckKeys = append(echoCheckKeys, "transient:"+imgMeta.ContentHash, "transient:blob:"+imgMeta.BlobHash)
			}
			if echoSup != nil && echoSup.ShouldSuppressClipboardEcho(echoCheckKeys) {
				suppressedEcho = true
				return nil
			}
			transientRecordKeys = append(transientRecordKeys, "transient:"+imgMeta.ContentHash, "transient:blob:"+imgMeta.BlobHash)

			thumbHash, thumbErr := hashFileSHA256(s.blobs.ThumbPath(imgMeta.BlobHash))
			thumbExists := thumbErr == nil
			needsThumb = !thumbExists

			contentHash = imgMeta.ContentHash
			byteSize = imgMeta.ByteSize
			metaMap["blobHash"] = imgMeta.BlobHash
			metaMap["thumbReady"] = thumbExists
			if thumbExists {
				metaMap["thumbHash"] = thumbHash
			}
			metaMap["width"] = imgMeta.Width
			metaMap["height"] = imgMeta.Height
			metaMap["format"] = "png"
			formats = []store.FormatRecord{{
				UTIType:  "public.png",
				ByteSize: imgMeta.ByteSize,
				BlobHash: imgMeta.BlobHash,
			}}

		case model.TypeFile:
			urlRec, fmtErr := s.makeFormatRecord(model.FileURLFormatUTI, rawFileJSON)
			if fmtErr != nil {
				return fmtErr
			}
			if readSyncedFilesOK && len(fileDataList) == len(normFiles) {
				rawNames := make([]string, len(normFiles))
				for i, fp := range normFiles {
					rawNames[i] = filepath.Base(fp)
				}
				safeNames := model.UniqueSafeFileNames(rawNames)
				syncedMetas := make([]model.SyncedFileMeta, 0, len(normFiles))
				formats = make([]store.FormatRecord, 0, len(normFiles)+1)
				formats = append(formats, urlRec)

				var actualTotal int64
				for i, data := range fileDataList {
					sum := sha256.Sum256(data)
					shaHex := hex.EncodeToString(sum[:])
					echoCheckKeys = append(echoCheckKeys, "relay:file-sha256:"+shaHex)
					if isTransientGeneratedSingleFile {
						echoCheckKeys = append(echoCheckKeys, "transient:file-sha256:"+shaHex)
					}
					transientRecordKeys = append(transientRecordKeys, "transient:file-sha256:"+shaHex)

					uti := model.FormatSyncedFileUTI(i)
					fRec, recErr := s.makeFormatRecord(uti, data)
					if recErr != nil {
						return recErr
					}
					formats = append(formats, fRec)
					actualTotal += int64(len(data))
					syncedMetas = append(syncedMetas, model.SyncedFileMeta{
						Name:      safeNames[i],
						ByteSize:  int64(len(data)),
						SHA256:    shaHex,
						UTI:       uti,
						ModTimeMs: fileStatInfos[i].modTimeMs,
					})
				}
				metaMap["fileSync"] = true
				metaMap["totalBytes"] = actualTotal
				metaMap["syncedFiles"] = syncedMetas
				contentHash = model.HashSyncedFiles(syncedMetas)
				byteSize = actualTotal
			} else {
				contentHash = model.HashFiles(normFiles)
				if singleFileRawSHA256 != "" {
					echoCheckKeys = append(echoCheckKeys, "relay:file-sha256:"+singleFileRawSHA256, "transient:file-sha256:"+singleFileRawSHA256)
				}
				byteSize = statTotalBytes
				if byteSize <= 0 {
					byteSize = urlRec.ByteSize
				}
				formats = []store.FormatRecord{urlRec}
			}
			echoCheckKeys = append(echoCheckKeys, "relay:"+contentHash)
			if isTransientGeneratedSingleFile {
				echoCheckKeys = append(echoCheckKeys, "transient:"+contentHash)
			}
			if echoSup != nil && echoSup.ShouldSuppressClipboardEcho(echoCheckKeys) {
				suppressedEcho = true
				return nil
			}
			transientRecordKeys = append(transientRecordKeys, "transient:"+contentHash)

		default:
			contentHash = model.HashText(plainText)
			echoCheckKeys = append(echoCheckKeys, "relay:"+contentHash, phraseEchoKey(plainText))
			if echoSup != nil && echoSup.ShouldSuppressClipboardEcho(echoCheckKeys) {
				suppressedEcho = true
				return nil
			}
			if matcher, ok := s.store.(store.ActivePhraseMatcher); ok && plainText != "" {
				matched, err := matcher.HasActivePhraseContent(ctx, plainText)
				if err != nil {
					return err
				}
				if matched {
					suppressedEcho = true
					return nil
				}
			}
			transientRecordKeys = append(transientRecordKeys, "transient:"+contentHash)

			plainRec, fmtErr := s.makeFormatRecord("public.utf8-plain-text", []byte(plainText))
			if fmtErr != nil {
				return fmtErr
			}
			byteSize = plainRec.ByteSize
			formats = append(formats, plainRec)
			for _, extra := range p.ExtraFormats {
				rec, extraErr := s.makeFormatRecord(extra.UTI, extra.Bytes)
				if extraErr != nil {
					return extraErr
				}
				formats = append(formats, rec)
			}
		}

		metaBytes, _ := json.Marshal(metaMap)
		var upsertErr error
		savedID, _, upsertErr = s.store.UpsertClipItem(ctx, store.UpsertRecord{
			ID:            id,
			ContentHash:   contentHash,
			PrimaryType:   p.PrimaryType,
			PlainText:     plainText,
			CharCount:     utf8.RuneCountInString(plainText),
			ByteSize:      byteSize,
			PreviewMeta:   string(metaBytes),
			SourceAppID:   p.SourceApp.BundleID,
			SourceAppName: p.SourceApp.Name,
			DeviceID:      cfg.DeviceID,
			NowMs:         nowMs,
			Formats:       formats,
		})
		if upsertErr != nil {
			storeFailed = true
			return upsertErr
		}
		if p.PrimaryType == model.TypeFile && len(localStagedMetas) > 0 {
			for _, lsm := range localStagedMetas {
				idx := lsm.Index
				if idx < 0 || idx >= len(ingestReadPaths) {
					continue
				}
				if _, stageErr := s.blobs.StageFileFromLocalPath(savedID, lsm.Name, ingestReadPaths[idx], hasPreStaged[idx], lsm.ModTimeMs); stageErr != nil {
					slog.Warn("stage local container file failed", "itemID", savedID, "name", lsm.Name, "err", stageErr)
				}
			}
		}
		if echoSup != nil && len(transientRecordKeys) > 0 {
			echoSup.RecordClipboardEcho(transientRecordKeys, 15*time.Second)
		}
		return nil
	}()
	if err != nil {
		if storeFailed && s.events != nil {
			s.events.Emit("app:toast", map[string]any{"level": "error", "message": "写入剪贴板历史失败: " + err.Error()})
		}
		return err
	}
	if suppressedEcho {
		return nil
	}

	if ctx.Err() == nil && p.SourceApp.BundleID != "" && s.appDetect != nil && !s.blobs.HasAppIcon(p.SourceApp.BundleID) {
		bundleID := p.SourceApp.BundleID
		if _, loaded := s.iconInFlight.LoadOrStore(bundleID, struct{}{}); !loaded {
			s.bgWg.Add(1)
			go func() {
				defer s.bgWg.Done()
				defer s.iconInFlight.Delete(bundleID)
				if ctx.Err() != nil {
					return
				}
				if pngBytes, err := s.appDetect.ExtractAppIconPNG(bundleID); err == nil && len(pngBytes) > 0 {
					if ctx.Err() != nil {
						return
					}
					_, _ = s.blobs.SaveAppIcon(bundleID, pngBytes)
				}
			}()
		}
	}

	if ctx.Err() == nil && p.PrimaryType == model.TypeImage && needsThumb {
		if blobHash, ok := metaMap["blobHash"].(string); ok && blobHash != "" {
			clonedMeta := make(map[string]any, len(metaMap))
			for k, v := range metaMap {
				clonedMeta[k] = v
			}
			job := thumbJob{itemID: savedID, blobHash: blobHash, metaMap: clonedMeta}
			select {
			case s.thumbCh <- job:
			default:
				s.bgWg.Add(1)
				go func() {
					defer s.bgWg.Done()
					s.processThumbJob(ctx, job)
				}()
			}
		}
	}

	s.emitChanged("ingested", savedID)
	return nil
}

func startOfLocalDayMs(now time.Time) int64 {
	y, m, d := now.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, now.Location()).UnixMilli()
}

func (s *DefaultService) ListItems(ctx context.Context, q model.ListQuery) (*model.ListResult, error) {
	return s.store.ListItems(ctx, q, startOfLocalDayMs(time.Now()))
}

func (s *DefaultService) LocateItem(ctx context.Context, id string, windowSize int) (*model.LocateResult, error) {
	return s.store.LocateItem(ctx, id, windowSize)
}

func (s *DefaultService) SetMultiPasteStepDelayForTest(d time.Duration) {
	s.multiPasteStepDelay = d
}

type fileStatInfo struct {
	exists    bool
	isDir     bool
	isRegular bool
	size      int64
	modTimeMs int64
}

func lstatFileWithTimeout(path string, timeout time.Duration) fileStatInfo {
	ch := make(chan fileStatInfo, 1)
	go func() {
		st, err := os.Lstat(path)
		if err != nil {
			ch <- fileStatInfo{exists: false}
			return
		}
		ch <- fileStatInfo{
			exists:    true,
			isDir:     st.IsDir(),
			isRegular: st.Mode().IsRegular(),
			size:      st.Size(),
			modTimeMs: st.ModTime().UnixMilli(),
		}
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case r := <-ch:
		return r
	case <-timer.C:
		return fileStatInfo{exists: false}
	}
}

func statWithTimeout(path string, timeout time.Duration) (exists bool, isDir bool, size int64) {
	type res struct {
		exists bool
		isDir  bool
		size   int64
	}
	ch := make(chan res, 1)
	go func() {
		st, err := os.Stat(path)
		if err != nil {
			ch <- res{exists: false}
			return
		}
		ch <- res{exists: true, isDir: st.IsDir(), size: st.Size()}
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case r := <-ch:
		return r.exists, r.isDir, r.size
	case <-timer.C:
		return false, false, 0
	}
}

func readRegularFilesWithinLimit(paths []string, maxTotalBytes int64) ([][]byte, int64, error) {
	if maxTotalBytes <= 0 || len(paths) == 0 {
		return nil, 0, errors.New("invalid read limit or empty paths")
	}
	out := make([][]byte, 0, len(paths))
	remaining := maxTotalBytes
	var total int64
	for _, p := range paths {
		f, err := os.Open(p)
		if err != nil {
			return nil, 0, err
		}
		st, statErr := f.Stat()
		if statErr != nil || !st.Mode().IsRegular() || st.Size() > remaining {
			_ = f.Close()
			if statErr != nil {
				return nil, 0, statErr
			}
			return nil, 0, errors.New("file is not regular or exceeds size limit")
		}
		data, readErr := io.ReadAll(io.LimitReader(f, remaining+1))
		_ = f.Close()
		if readErr != nil {
			return nil, 0, readErr
		}
		if int64(len(data)) > remaining {
			return nil, 0, errors.New("file exceeds remaining size limit")
		}
		out = append(out, data)
		total += int64(len(data))
		remaining -= int64(len(data))
	}
	return out, total, nil
}

func (s *DefaultService) isSyncedFileFormatCached(sf model.SyncedFileMeta, formatByUTI map[string]store.FormatRecord) bool {
	f, ok := formatByUTI[sf.UTI]
	if !ok {
		return false
	}
	if f.BlobHash == "" {
		return int64(len(f.InlineData)) == sf.ByteSize
	}
	return s.blobs.HasLocalBlob(f.BlobHash)
}

func (s *DefaultService) readLocalFilePaths(ctx context.Context, formats []store.FormatRecord) ([]string, bool) {
	var paths []string
	foundFormat := false
	for _, f := range formats {
		if f.UTIType == model.FileURLFormatUTI {
			foundFormat = true
			if raw, err := s.readFormatBytes(ctx, f); err == nil {
				_ = json.Unmarshal(raw, &paths)
			}
		}
	}
	if !foundFormat {
		return nil, false
	}
	clean := make([]string, 0, len(paths))
	for _, p := range paths {
		if p != "" {
			clean = append(clean, p)
		}
	}
	if len(clean) == 0 {
		return nil, false
	}
	allExist := true
	for _, p := range clean {
		ex, _, _ := statWithTimeout(p, 150*time.Millisecond)
		if !ex {
			allExist = false
			break
		}
	}
	return clean, allExist
}

func (s *DefaultService) materializeSyncedFiles(
	ctx context.Context,
	itemID string,
	syncedFiles []model.SyncedFileMeta,
	formats []store.FormatRecord,
) ([]string, error) {
	if len(syncedFiles) == 0 {
		return nil, errors.New("no synced files available")
	}
	formatByUTI := make(map[string]store.FormatRecord, len(formats))
	for _, f := range formats {
		formatByUTI[f.UTIType] = f
	}
	rawNames := make([]string, len(syncedFiles))
	for i, sf := range syncedFiles {
		rawNames[i] = sf.Name
	}
	safeNames := model.UniqueSafeFileNames(rawNames)

	stagedPaths := make([]string, 0, len(syncedFiles))
	for i, sf := range syncedFiles {
		f, ok := formatByUTI[sf.UTI]
		if !ok {
			return nil, fmt.Errorf("missing synced file payload for %s", safeNames[i])
		}
		var (
			staged string
			err    error
		)
		if f.BlobHash != "" {
			staged, err = s.blobs.StageFileFromBlob(ctx, itemID, safeNames[i], f.BlobHash, sf.ModTimeMs)
		} else {
			staged, err = s.blobs.StageFileBytes(itemID, safeNames[i], f.InlineData, sf.ModTimeMs)
		}
		if err != nil {
			return nil, err
		}
		stagedPaths = append(stagedPaths, staged)
	}
	return stagedPaths, nil
}

func hasRestrictedExternalPaths(paths []string, previewMeta string) bool {
	if _, containerStaged := model.ParseLocalStagedFilesMeta(previewMeta); containerStaged {
		return true
	}
	for _, p := range paths {
		if model.IsExternalAppContainerPath(p) {
			return true
		}
	}
	return false
}

func canUseAllLocalPathsDirectly(paths []string, allLocalExist bool, previewMeta string) bool {
	return allLocalExist && len(paths) > 0 && !hasRestrictedExternalPaths(paths, previewMeta)
}

func (s *DefaultService) resolveFileEntryAt(
	ctx context.Context,
	detail *model.ClipItemDetail,
	localPaths []string,
	syncedFiles []model.SyncedFileMeta,
	hasSynced bool,
	localStagedByIdx map[int]model.LocalStagedFileMeta,
	containerStaged bool,
	formatByUTI map[string]store.FormatRecord,
	safeNames []string,
	idx int,
	allowRemoteFetch bool,
) (resolvedPath string, isRestrictedErr bool, err error) {
	var origPath string
	if idx < len(localPaths) {
		origPath = localPaths[idx]
	}
	isRestricted := origPath != "" && (containerStaged || model.IsExternalAppContainerPath(origPath))

	if !isRestricted && origPath != "" {
		ex, _, _ := statWithTimeout(origPath, 180*time.Millisecond)
		if ex {
			return origPath, false, nil
		}
	}

	if hasSynced && idx < len(syncedFiles) {
		sf := syncedFiles[idx]
		f, ok := formatByUTI[sf.UTI]
		if !ok {
			return "", false, fmt.Errorf("文件同步载荷缺失: %s", safeNames[idx])
		}
		if !allowRemoteFetch && !s.isSyncedFileFormatCached(sf, formatByUTI) {
			return "", isRestricted, errors.New("云端文件内容尚未缓存到本地")
		}
		var (
			staged   string
			stageErr error
		)
		if f.BlobHash != "" {
			staged, stageErr = s.blobs.StageFileFromBlob(ctx, detail.ID, safeNames[idx], f.BlobHash, sf.ModTimeMs)
		} else {
			staged, stageErr = s.blobs.StageFileBytes(detail.ID, safeNames[idx], f.InlineData, sf.ModTimeMs)
		}
		if stageErr != nil {
			return "", false, stageErr
		}
		return staged, false, nil
	}

	if lsm, ok := localStagedByIdx[idx]; ok {
		if staged := s.blobs.StagedFilePath(detail.ID, lsm.Name); staged != "" {
			if st, stErr := os.Stat(staged); stErr == nil && !st.IsDir() {
				return staged, false, nil
			}
		}
	}

	if idx < len(safeNames) && safeNames[idx] != "" {
		if cand := s.blobs.StagedFilePath(detail.ID, safeNames[idx]); cand != "" {
			if st, stErr := os.Stat(cand); stErr == nil && !st.IsDir() {
				return cand, false, nil
			}
		}
	}

	if isRestricted && origPath != "" {
		// 兼容旧历史记录：若本进程拥有完全磁盘访问权限可直接读到原沙盒容器文件，按需复制到 ClipGear 暂存目录后再提供给外部应用粘贴/打开
		ex, isDir, _ := statWithTimeout(origPath, 180*time.Millisecond)
		if ex && !isDir && idx < len(safeNames) && safeNames[idx] != "" {
			if staged, stErr := s.blobs.StageFileFromLocalPath(detail.ID, safeNames[idx], origPath, false, 0); stErr == nil {
				return staged, false, nil
			}
		}
		return "", true, errors.New("原文件位于应用沙盒容器内且未缓存本地副本，请在原应用中重新复制该文件")
	}

	return origPath, false, errors.New("原本地文件已被移动或删除，且该记录未同步文件内容")
}

func (s *DefaultService) buildFileAccessContext(
	ctx context.Context,
	detail *model.ClipItemDetail,
	formats []store.FormatRecord,
) (
	localPaths []string,
	allLocalOK bool,
	syncedFiles []model.SyncedFileMeta,
	hasSynced bool,
	localStagedByIdx map[int]model.LocalStagedFileMeta,
	containerStaged bool,
	formatByUTI map[string]store.FormatRecord,
	safeNames []string,
	totalCount int,
) {
	syncedFiles, _, hasSynced = model.ParseSyncedFilesMeta(detail.PreviewMeta)
	localStagedByIdx, containerStaged = model.ParseLocalStagedFilesMeta(detail.PreviewMeta)
	localPaths, allLocalOK = s.readLocalFilePaths(ctx, formats)
	if len(localPaths) == 0 && !hasSynced && detail.PlainText != "" {
		for _, p := range strings.Split(detail.PlainText, "\n") {
			if trimmed := strings.TrimSpace(p); trimmed != "" {
				localPaths = append(localPaths, trimmed)
			}
		}
	}
	formatByUTI = make(map[string]store.FormatRecord, len(formats))
	for _, f := range formats {
		formatByUTI[f.UTIType] = f
	}
	totalCount = max(len(localPaths), len(syncedFiles))
	if totalCount > 0 {
		rawNames := make([]string, totalCount)
		for i := 0; i < totalCount; i++ {
			switch {
			case hasSynced && i < len(syncedFiles) && syncedFiles[i].Name != "":
				rawNames[i] = syncedFiles[i].Name
			case i < len(localPaths) && localPaths[i] != "":
				rawNames[i] = filepath.Base(localPaths[i])
			default:
				rawNames[i] = "file"
			}
		}
		safeNames = model.UniqueSafeFileNames(rawNames)
	}
	return
}

func (s *DefaultService) GetItemDetail(ctx context.Context, id string) (*model.ClipItemDetail, error) {
	detail, formats, err := s.store.GetItemByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if detail.PrimaryType == model.TypeFile {
		formatByUTI := make(map[string]store.FormatRecord, len(formats))
		for _, f := range formats {
			formatByUTI[f.UTIType] = f
		}
		syncedFiles, _, hasSynced := model.ParseSyncedFilesMeta(detail.PreviewMeta)
		localStagedByIdx, containerStaged := model.ParseLocalStagedFilesMeta(detail.PreviewMeta)
		localPaths, _ := s.readLocalFilePaths(ctx, formats)

		if len(localPaths) == 0 && hasSynced {
			entries := make([]model.FileEntryStatus, len(syncedFiles))
			for i, sf := range syncedFiles {
				cached := s.isSyncedFileFormatCached(sf, formatByUTI)
				stagedPath := s.blobs.StagedFilePath(detail.ID, sf.Name)
				stagedExists := false
				if stagedPath != "" {
					if st, stErr := os.Stat(stagedPath); stErr == nil && !st.IsDir() {
						stagedExists = true
					}
				}
				entries[i] = model.FileEntryStatus{
					Path:     sf.Name,
					Name:     sf.Name,
					ByteSize: sf.ByteSize,
					IsDir:    false,
					Exists:   stagedExists,
					Synced:   true,
					Cached:   cached,
				}
			}
			detail.Files = entries
			return detail, nil
		}

		paths := localPaths
		if len(paths) == 0 && detail.PlainText != "" {
			for _, p := range strings.Split(detail.PlainText, "\n") {
				if p != "" {
					paths = append(paths, p)
				}
			}
		}
		entries := make([]model.FileEntryStatus, len(paths))
		var wg sync.WaitGroup
		for idx, p := range paths {
			wg.Add(1)
			go func(i int, targetPath string) {
				defer wg.Done()
				rawEx, dir, sz := statWithTimeout(targetPath, 200*time.Millisecond)
				isRestricted := containerStaged || model.IsExternalAppContainerPath(targetPath)
				ex := rawEx
				if isRestricted && hasSynced {
					// 外部沙盒容器原路径不能直接供目标应用粘贴，标记 Exists=false 以便详情页展示「已缓存可粘贴」状态
					ex = false
				}
				entry := model.FileEntryStatus{
					Path:     targetPath,
					Name:     filepath.Base(targetPath),
					ByteSize: sz,
					IsDir:    dir,
					Exists:   ex,
				}
				if hasSynced && i < len(syncedFiles) {
					entry.Synced = true
					entry.Cached = s.isSyncedFileFormatCached(syncedFiles[i], formatByUTI)
					if !entry.Exists && syncedFiles[i].ByteSize > 0 {
						entry.ByteSize = syncedFiles[i].ByteSize
					}
				} else if lsm, ok := localStagedByIdx[i]; ok {
					stagedOK := false
					if stagedPath := s.blobs.StagedFilePath(detail.ID, lsm.Name); stagedPath != "" {
						if st, stErr := os.Stat(stagedPath); stErr == nil && !st.IsDir() {
							stagedOK = true
							entry.Exists = true
							entry.Cached = true
							entry.ByteSize = st.Size()
						}
					}
					if !stagedOK && isRestricted && !(rawEx && !dir) {
						entry.Exists = false
					}
					if entry.ByteSize == 0 && lsm.ByteSize > 0 {
						entry.ByteSize = lsm.ByteSize
					}
				} else if isRestricted && dir {
					entry.Exists = false
				}
				entries[i] = entry
			}(idx, p)
		}
		wg.Wait()
		detail.Files = entries
	}
	return detail, nil
}

func (s *DefaultService) UpdateItemText(ctx context.Context, id string, newText string) (*model.ClipItemDetail, error) {
	newType, metaMap := capture.ClassifyTextValue(newText)
	metaJSON, _ := json.Marshal(metaMap)
	newHash := model.HashText(newText)

	survivingID, err := func() (string, error) {
		s.blobMu.RLock()
		defer s.blobMu.RUnlock()

		fmtRec, fmtErr := s.makeFormatRecord("public.utf8-plain-text", []byte(newText))
		if fmtErr != nil {
			return "", fmtErr
		}
		return s.store.UpdateItemText(ctx, id, newText, newHash, newType, string(metaJSON), fmtRec, time.Now().UnixMilli())
	}()
	if err != nil {
		return nil, err
	}
	s.emitChanged("updated", survivingID)
	return s.GetItemDetail(ctx, survivingID)
}

func (s *DefaultService) EnsureItemBlobs(ctx context.Context, id string, mode model.PasteMode) error {
	detail, formats, err := s.store.GetItemByID(ctx, id)
	if err != nil {
		return err
	}
	if mode == model.PastePlainText {
		return nil
	}
	if detail.PrimaryType == model.TypeFile {
		localPaths, allLocalOK := s.readLocalFilePaths(ctx, formats)
		if canUseAllLocalPathsDirectly(localPaths, allLocalOK, detail.PreviewMeta) {
			return nil
		}
		if syncedFiles, _, hasSynced := model.ParseSyncedFilesMeta(detail.PreviewMeta); hasSynced {
			_, err := s.materializeSyncedFiles(ctx, detail.ID, syncedFiles, formats)
			return err
		}
		if f, ok := findFormatByUTI(formats, model.FileURLFormatUTI); ok && f.BlobHash != "" {
			return s.blobs.EnsureBlob(ctx, f.BlobHash)
		}
		return nil
	}
	seen := make(map[string]struct{}, len(formats))
	for _, f := range formats {
		if f.BlobHash == "" {
			continue
		}
		if _, ok := seen[f.BlobHash]; ok {
			continue
		}
		seen[f.BlobHash] = struct{}{}
		if err := s.blobs.EnsureBlob(ctx, f.BlobHash); err != nil {
			return err
		}
	}
	return nil
}

func findFormatByUTI(formats []store.FormatRecord, uti string) (store.FormatRecord, bool) {
	for _, f := range formats {
		if f.UTIType == uti {
			return f, true
		}
	}
	return store.FormatRecord{}, false
}

func dedupNonEmptyIDs(ids []string) []string {
	seen := make(map[string]struct{}, len(ids))
	out := make([]string, 0, len(ids))
	for _, raw := range ids {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func collectDetailEchoKeys(detail *model.ClipItemDetail) []string {
	if detail == nil {
		return nil
	}
	var keys []string
	if detail.ContentHash != "" {
		keys = append(keys, "relay:"+detail.ContentHash, "transient:"+detail.ContentHash)
	}
	if detail.PreviewMeta != "" {
		var metaMap map[string]any
		if json.Unmarshal([]byte(detail.PreviewMeta), &metaMap) == nil {
			if bh, _ := metaMap["blobHash"].(string); bh != "" {
				keys = append(keys, "relay:blob:"+bh, "transient:blob:"+bh)
			}
		}
		if syncedFiles, _, hasSynced := model.ParseSyncedFilesMeta(detail.PreviewMeta); hasSynced {
			for _, sf := range syncedFiles {
				if sf.SHA256 != "" {
					low := strings.ToLower(sf.SHA256)
					keys = append(keys, "relay:file-sha256:"+low, "transient:file-sha256:"+low)
				}
			}
		}
	}
	return keys
}

func (s *DefaultService) resolveItemPlainText(ctx context.Context, detail *model.ClipItemDetail, formats []store.FormatRecord) string {
	plainOut := detail.PlainText
	if detail.PrimaryType == model.TypeFile {
		localPaths, allLocalOK, syncedFiles, hasSynced, localStagedByIdx, containerStaged, formatByUTI, safeNames, totalCount :=
			s.buildFileAccessContext(ctx, detail, formats)
		if canUseAllLocalPathsDirectly(localPaths, allLocalOK, detail.PreviewMeta) {
			return strings.Join(localPaths, "\n")
		}
		if totalCount > 0 {
			resolved := make([]string, 0, totalCount)
			allOK := true
			for i := 0; i < totalCount; i++ {
				p, _, err := s.resolveFileEntryAt(
					ctx, detail, localPaths, syncedFiles, hasSynced,
					localStagedByIdx, containerStaged, formatByUTI, safeNames, i, false,
				)
				if err != nil || p == "" {
					allOK = false
					break
				}
				resolved = append(resolved, p)
			}
			if allOK && len(resolved) > 0 {
				plainOut = strings.Join(resolved, "\n")
			}
		}
	}
	return plainOut
}

func (s *DefaultService) resolveItemFilePaths(ctx context.Context, detail *model.ClipItemDetail, formats []store.FormatRecord) ([]string, error) {
	localPaths, allLocalOK, syncedFiles, hasSynced, localStagedByIdx, containerStaged, formatByUTI, safeNames, totalCount :=
		s.buildFileAccessContext(ctx, detail, formats)
	if canUseAllLocalPathsDirectly(localPaths, allLocalOK, detail.PreviewMeta) {
		return localPaths, nil
	}
	if totalCount == 0 {
		return localPaths, nil
	}
	resolved := make([]string, 0, totalCount)
	for i := 0; i < totalCount; i++ {
		p, isRestrictedErr, err := s.resolveFileEntryAt(
			ctx, detail, localPaths, syncedFiles, hasSynced,
			localStagedByIdx, containerStaged, formatByUTI, safeNames, i, true,
		)
		if err != nil {
			if hasSynced || isRestrictedErr {
				return nil, err
			}
			if i < len(localPaths) && localPaths[i] != "" {
				resolved = append(resolved, localPaths[i])
			}
			continue
		}
		resolved = append(resolved, p)
	}
	return resolved, nil
}

func extractHTMLBodyFragment(rawHTML string) string {
	const startMarker = "<!--StartFragment-->"
	const endMarker = "<!--EndFragment-->"
	if sIdx := strings.Index(rawHTML, startMarker); sIdx >= 0 {
		rest := rawHTML[sIdx+len(startMarker):]
		if eIdx := strings.Index(rest, endMarker); eIdx >= 0 {
			return strings.TrimSpace(rest[:eIdx])
		}
	}
	lower := strings.ToLower(rawHTML)
	if bStart := strings.Index(lower, "<body"); bStart >= 0 {
		if gt := strings.IndexByte(rawHTML[bStart:], '>'); gt >= 0 {
			contentStart := bStart + gt + 1
			if bEnd := strings.LastIndex(lower, "</body>"); bEnd >= contentStart {
				return strings.TrimSpace(rawHTML[contentStart:bEnd])
			}
		}
	}
	return strings.TrimSpace(rawHTML)
}

func plainTextToHTMLBlock(plain string) string {
	normalized := strings.ReplaceAll(plain, "\r\n", "\n")
	escaped := html.EscapeString(normalized)
	return "<div>" + strings.ReplaceAll(escaped, "\n", "<br>") + "</div>"
}

func (s *DefaultService) PasteItem(ctx context.Context, id string, mode model.PasteMode) error {
	s.pasteMu.Lock()
	defer s.pasteMu.Unlock()
	detail, formats, err := s.store.GetItemByID(ctx, id)
	if err != nil {
		return err
	}

	var pastedFilePaths []string
	if mode == model.PastePlainText {
		plainOut := s.resolveItemPlainText(ctx, detail, formats)
		err = s.clipboard.WriteFormats([]platform.FormatData{
			{UTI: "public.utf8-plain-text", Bytes: []byte(plainOut)},
		}, nil, true)
	} else if detail.PrimaryType == model.TypeFile {
		pastedFilePaths, err = s.resolveItemFilePaths(ctx, detail, formats)
		if err == nil {
			err = s.clipboard.WriteFormats(nil, pastedFilePaths, true)
		}
	} else {
		outFormats := make([]platform.FormatData, 0, len(formats))
		for _, f := range formats {
			raw, readErr := s.readFormatBytes(ctx, f)
			if readErr != nil {
				return readErr
			}
			outFormats = append(outFormats, platform.FormatData{UTI: f.UTIType, Bytes: raw})
		}
		err = s.clipboard.WriteFormats(outFormats, nil, true)
	}
	if err != nil {
		if s.events != nil {
			s.events.Emit("app:toast", map[string]any{"level": "error", "message": "写入系统剪贴板失败: " + err.Error()})
		}
		return err
	}

	if echoSup, ok := s.store.(store.ClipboardEchoSuppressor); ok {
		echoKeys := collectDetailEchoKeys(detail)
		if len(pastedFilePaths) > 0 {
			if norm := model.NormalizeFilePaths(pastedFilePaths); len(norm) > 0 {
				fh := model.HashFiles(norm)
				echoKeys = append(echoKeys, "relay:"+fh, "transient:"+fh)
			}
		}
		echoSup.RecordClipboardEcho(echoKeys, 10*time.Second)
	}

	if s.cfgMgr.Get().MoveToTopOnPaste {
		_ = s.store.TouchCopiedAt(ctx, id, time.Now().UnixMilli())
		s.emitChanged("updated", id)
	}

	trusted := s.win.IsAccessibilityTrusted(false)
	if pasteErr := s.win.RestoreFocusAndPaste(trusted); pasteErr != nil {
		if s.events != nil {
			s.events.Emit("app:toast", map[string]any{"level": "error", "message": "恢复焦点或自动粘贴失败: " + pasteErr.Error()})
		}
		return pasteErr
	}
	return nil
}

func (s *DefaultService) touchMultipleCopiedAt(ctx context.Context, ids []string) {
	if len(ids) == 0 || !s.cfgMgr.Get().MoveToTopOnPaste {
		return
	}
	baseNow := time.Now().UnixMilli()
	for i := len(ids) - 1; i >= 0; i-- {
		ts := baseNow + int64(len(ids)-1-i)
		_ = s.store.TouchCopiedAt(ctx, ids[i], ts)
	}
	s.emitChanged("updated", ids[0])
}

func (s *DefaultService) PasteItems(ctx context.Context, ids []string, mode model.PasteMode) error {
	cleanIDs := dedupNonEmptyIDs(ids)
	if len(cleanIDs) == 0 {
		return nil
	}
	if len(cleanIDs) == 1 {
		return s.PasteItem(ctx, cleanIDs[0], mode)
	}
	s.pasteMu.Lock()
	defer s.pasteMu.Unlock()

	type loadedEntry struct {
		detail  *model.ClipItemDetail
		formats []store.FormatRecord
	}
	entries := make([]loadedEntry, 0, len(cleanIDs))
	var echoKeys []string
	for _, id := range cleanIDs {
		detail, formats, err := s.store.GetItemByID(ctx, id)
		if err != nil {
			return err
		}
		entries = append(entries, loadedEntry{detail: detail, formats: formats})
		echoKeys = append(echoKeys, collectDetailEchoKeys(detail)...)
	}

	if mode == model.PastePlainText {
		plainParts := make([]string, 0, len(entries))
		for _, ent := range entries {
			if ent.detail.PrimaryType == model.TypeImage && strings.TrimSpace(ent.detail.PlainText) == "" {
				continue
			}
			plainParts = append(plainParts, s.resolveItemPlainText(ctx, ent.detail, ent.formats))
		}
		if len(plainParts) == 0 {
			err := errors.New("所选图片记录不包含纯文本内容")
			if s.events != nil {
				s.events.Emit("app:toast", map[string]any{"level": "error", "message": err.Error()})
			}
			return err
		}
		mergedPlain := strings.Join(plainParts, "\n")
		mergedHash := model.HashText(mergedPlain)
		echoKeys = append(echoKeys, "relay:"+mergedHash, "transient:"+mergedHash)
		if echoSup, ok := s.store.(store.ClipboardEchoSuppressor); ok {
			echoSup.RecordClipboardEcho(echoKeys, 10*time.Second)
		}
		if err := s.clipboard.WriteFormats([]platform.FormatData{
			{UTI: "public.utf8-plain-text", Bytes: []byte(mergedPlain)},
		}, nil, true); err != nil {
			if s.events != nil {
				s.events.Emit("app:toast", map[string]any{"level": "error", "message": "写入系统剪贴板失败: " + err.Error()})
			}
			return err
		}
		s.touchMultipleCopiedAt(ctx, cleanIDs)
		trusted := s.win.IsAccessibilityTrusted(false)
		if pasteErr := s.win.RestoreFocusAndPaste(trusted); pasteErr != nil {
			if s.events != nil {
				s.events.Emit("app:toast", map[string]any{"level": "error", "message": "恢复焦点或自动粘贴失败: " + pasteErr.Error()})
			}
			return pasteErr
		}
		return nil
	}

	type pasteBatch struct {
		formats  []platform.FormatData
		fileURLs []string
	}

	var batches []pasteBatch
	idx := 0
	for idx < len(entries) {
		cur := entries[idx]
		switch cur.detail.PrimaryType {
		case model.TypeFile:
			var combinedPaths []string
			seenPaths := make(map[string]struct{})
			for idx < len(entries) && entries[idx].detail.PrimaryType == model.TypeFile {
				paths, fErr := s.resolveItemFilePaths(ctx, entries[idx].detail, entries[idx].formats)
				if fErr != nil {
					return fErr
				}
				for _, p := range paths {
					if _, dup := seenPaths[p]; !dup {
						seenPaths[p] = struct{}{}
						combinedPaths = append(combinedPaths, p)
					}
				}
				idx++
			}
			if len(combinedPaths) > 0 {
				norm := model.NormalizeFilePaths(combinedPaths)
				if len(norm) > 0 {
					fh := model.HashFiles(norm)
					echoKeys = append(echoKeys, "relay:"+fh, "transient:"+fh)
				}
				batches = append(batches, pasteBatch{fileURLs: combinedPaths})
			}

		case model.TypeImage:
			outFormats := make([]platform.FormatData, 0, len(cur.formats))
			for _, f := range cur.formats {
				raw, readErr := s.readFormatBytes(ctx, f)
				if readErr != nil {
					return readErr
				}
				outFormats = append(outFormats, platform.FormatData{UTI: f.UTIType, Bytes: raw})
			}
			batches = append(batches, pasteBatch{formats: outFormats})
			idx++

		default:
			var plainParts []string
			var htmlBlocks []string
			hasHTML := false
			for idx < len(entries) &&
				entries[idx].detail.PrimaryType != model.TypeFile &&
				entries[idx].detail.PrimaryType != model.TypeImage {
				ent := entries[idx]
				plain := ent.detail.PlainText
				plainParts = append(plainParts, plain)
				if htmlFmt, ok := findFormatByUTI(ent.formats, "public.html"); ok {
					if rawHTML, rErr := s.readFormatBytes(ctx, htmlFmt); rErr == nil && len(rawHTML) > 0 {
						frag := extractHTMLBodyFragment(string(rawHTML))
						if frag != "" {
							hasHTML = true
							htmlBlocks = append(htmlBlocks, "<div>"+frag+"</div>")
							idx++
							continue
						}
					}
				}
				htmlBlocks = append(htmlBlocks, plainTextToHTMLBlock(plain))
				idx++
			}
			mergedPlain := strings.Join(plainParts, "\n")
			mergedHash := model.HashText(mergedPlain)
			echoKeys = append(echoKeys, "relay:"+mergedHash, "transient:"+mergedHash)
			batchFormats := []platform.FormatData{
				{UTI: "public.utf8-plain-text", Bytes: []byte(mergedPlain)},
			}
			if hasHTML {
				batchFormats = append(batchFormats, platform.FormatData{
					UTI:   "public.html",
					Bytes: []byte(strings.Join(htmlBlocks, "")),
				})
			}
			batches = append(batches, pasteBatch{formats: batchFormats})
		}
	}

	if len(batches) == 0 {
		return nil
	}

	trusted := s.win.IsAccessibilityTrusted(false)
	if len(batches) > 1 && !trusted {
		err := errors.New("包含图片或混合类型的多选粘贴需要先开启自动粘贴权限")
		if s.events != nil {
			s.events.Emit("app:toast", map[string]any{"level": "error", "message": err.Error()})
		}
		return err
	}

	if echoSup, ok := s.store.(store.ClipboardEchoSuppressor); ok {
		echoSup.RecordClipboardEcho(echoKeys, 10*time.Second)
	}

	if len(batches) == 1 {
		b := batches[0]
		if err := s.clipboard.WriteFormats(b.formats, b.fileURLs, true); err != nil {
			if s.events != nil {
				s.events.Emit("app:toast", map[string]any{"level": "error", "message": "写入系统剪贴板失败: " + err.Error()})
			}
			return err
		}
		s.touchMultipleCopiedAt(ctx, cleanIDs)
		if pasteErr := s.win.RestoreFocusAndPaste(trusted); pasteErr != nil {
			if s.events != nil {
				s.events.Emit("app:toast", map[string]any{"level": "error", "message": "恢复焦点或自动粘贴失败: " + pasteErr.Error()})
			}
			return pasteErr
		}
		return nil
	}

	for i, b := range batches {
		if err := s.clipboard.WriteFormats(b.formats, b.fileURLs, true); err != nil {
			if s.events != nil {
				s.events.Emit("app:toast", map[string]any{"level": "error", "message": "写入系统剪贴板失败: " + err.Error()})
			}
			return err
		}
		var pasteErr error
		if submitter, ok := s.win.(platform.PasteSubmitter); ok {
			pasteErr = submitter.RestoreFocusAndPasteWithOptions(true, false)
		} else {
			pasteErr = s.win.RestoreFocusAndPaste(true)
		}
		if pasteErr != nil {
			if s.events != nil {
				s.events.Emit("app:toast", map[string]any{"level": "error", "message": "恢复焦点或自动粘贴失败: " + pasteErr.Error()})
			}
			return pasteErr
		}
		if i < len(batches)-1 && s.multiPasteStepDelay > 0 {
			time.Sleep(s.multiPasteStepDelay)
		}
	}
	s.touchMultipleCopiedAt(ctx, cleanIDs)
	return nil
}

func (s *DefaultService) PrepareSaveAs(ctx context.Context, id string) (*model.SaveAsPlan, error) {
	detail, formats, err := s.store.GetItemByID(ctx, id)
	if err != nil {
		return nil, err
	}
	switch detail.PrimaryType {
	case model.TypeImage:
		ts := detail.LastCopiedAt
		if ts <= 0 {
			ts = time.Now().UnixMilli()
		}
		defaultName := fmt.Sprintf("ClipGear_%s.png", time.UnixMilli(ts).Format("20060102_150405"))
		return &model.SaveAsPlan{
			ItemID:          detail.ID,
			PrimaryType:     model.TypeImage,
			Mode:            model.SaveAsSingleFile,
			DefaultFileName: defaultName,
			FileCount:       1,
		}, nil

	case model.TypeFile:
		localPaths, allLocalOK, syncedFiles, hasSynced, localStagedByIdx, containerStaged, formatByUTI, safeNames, totalCount :=
			s.buildFileAccessContext(ctx, detail, formats)
		directLocalOK := canUseAllLocalPathsDirectly(localPaths, allLocalOK, detail.PreviewMeta)
		if directLocalOK {
			if len(localPaths) == 1 {
				_, isDir, _ := statWithTimeout(localPaths[0], 200*time.Millisecond)
				if !isDir {
					return &model.SaveAsPlan{
						ItemID:          detail.ID,
						PrimaryType:     model.TypeFile,
						Mode:            model.SaveAsSingleFile,
						DefaultFileName: model.SanitizeFileName(filepath.Base(localPaths[0])),
						FileCount:       1,
					}, nil
				}
				return &model.SaveAsPlan{
					ItemID:      detail.ID,
					PrimaryType: model.TypeFile,
					Mode:        model.SaveAsDirectory,
					FileCount:   1,
				}, nil
			}
			return &model.SaveAsPlan{
				ItemID:      detail.ID,
				PrimaryType: model.TypeFile,
				Mode:        model.SaveAsDirectory,
				FileCount:   len(localPaths),
			}, nil
		}
		if hasSynced {
			if len(syncedFiles) == 1 {
				return &model.SaveAsPlan{
					ItemID:          detail.ID,
					PrimaryType:     model.TypeFile,
					Mode:            model.SaveAsSingleFile,
					DefaultFileName: model.SanitizeFileName(syncedFiles[0].Name),
					FileCount:       1,
				}, nil
			}
			return &model.SaveAsPlan{
				ItemID:      detail.ID,
				PrimaryType: model.TypeFile,
				Mode:        model.SaveAsDirectory,
				FileCount:   len(syncedFiles),
			}, nil
		}
		if totalCount > 0 {
			resolved := make([]string, 0, totalCount)
			var firstErr error
			for i := 0; i < totalCount; i++ {
				p, _, rErr := s.resolveFileEntryAt(
					ctx, detail, localPaths, syncedFiles, hasSynced,
					localStagedByIdx, containerStaged, formatByUTI, safeNames, i, false,
				)
				if rErr != nil {
					firstErr = rErr
					break
				}
				resolved = append(resolved, p)
			}
			if firstErr == nil && len(resolved) == totalCount {
				if len(resolved) == 1 {
					_, isDir, _ := statWithTimeout(resolved[0], 200*time.Millisecond)
					if !isDir {
						return &model.SaveAsPlan{
							ItemID:          detail.ID,
							PrimaryType:     model.TypeFile,
							Mode:            model.SaveAsSingleFile,
							DefaultFileName: model.SanitizeFileName(filepath.Base(resolved[0])),
							FileCount:       1,
						}, nil
					}
					return &model.SaveAsPlan{
						ItemID:      detail.ID,
						PrimaryType: model.TypeFile,
						Mode:        model.SaveAsDirectory,
						FileCount:   1,
					}, nil
				}
				return &model.SaveAsPlan{
					ItemID:      detail.ID,
					PrimaryType: model.TypeFile,
					Mode:        model.SaveAsDirectory,
					FileCount:   len(resolved),
				}, nil
			}
			if firstErr != nil {
				return nil, firstErr
			}
		}
		return nil, errors.New("原本地文件已被移动或删除，且该记录未同步文件内容")

	default:
		return nil, errors.New("当前记录类型不支持另存为")
	}
}

func (s *DefaultService) SaveItemToPath(ctx context.Context, id string, destPath string) (string, error) {
	cleanedDest := strings.TrimSpace(destPath)
	if cleanedDest == "" {
		return "", errors.New("目标保存路径不能为空")
	}
	cleanedDest = filepath.Clean(cleanedDest)

	detail, formats, err := s.store.GetItemByID(ctx, id)
	if err != nil {
		return "", err
	}

	switch detail.PrimaryType {
	case model.TypeImage:
		if filepath.Ext(cleanedDest) == "" {
			cleanedDest += ".png"
		}
		for _, f := range formats {
			if f.UTIType == "public.png" || f.UTIType == "public.tiff" {
				if f.BlobHash != "" {
					if err := s.blobs.EnsureBlob(ctx, f.BlobHash); err != nil {
						return "", err
					}
					if err := copyFileAtomic(s.blobs.BlobPath(f.BlobHash), cleanedDest, 0); err != nil {
						return "", err
					}
					return cleanedDest, nil
				}
				if err := writeBytesToFileAtomic(cleanedDest, f.InlineData, 0); err != nil {
					return "", err
				}
				return cleanedDest, nil
			}
		}
		var metaMap map[string]any
		if detail.PreviewMeta != "" && json.Unmarshal([]byte(detail.PreviewMeta), &metaMap) == nil {
			if bh, _ := metaMap["blobHash"].(string); bh != "" {
				if err := s.blobs.EnsureBlob(ctx, bh); err != nil {
					return "", err
				}
				if err := copyFileAtomic(s.blobs.BlobPath(bh), cleanedDest, 0); err != nil {
					return "", err
				}
				return cleanedDest, nil
			}
		}
		return "", errors.New("未找到可导出的图片数据")

	case model.TypeFile:
		plan, planErr := s.PrepareSaveAs(ctx, id)
		if planErr != nil {
			return "", planErr
		}
		localPaths, allLocalOK, syncedFiles, hasSynced, localStagedByIdx, containerStaged, formatByUTI, safeNames, totalCount :=
			s.buildFileAccessContext(ctx, detail, formats)
		directLocalOK := canUseAllLocalPathsDirectly(localPaths, allLocalOK, detail.PreviewMeta)

		resolveAllStagedLocal := func() ([]string, error) {
			if totalCount == 0 {
				return nil, errors.New("未找到可导出的文件内容")
			}
			out := make([]string, 0, totalCount)
			for i := 0; i < totalCount; i++ {
				p, _, rErr := s.resolveFileEntryAt(
					ctx, detail, localPaths, syncedFiles, hasSynced,
					localStagedByIdx, containerStaged, formatByUTI, safeNames, i, true,
				)
				if rErr != nil {
					return nil, rErr
				}
				out = append(out, p)
			}
			return out, nil
		}

		if plan.Mode == model.SaveAsSingleFile {
			if directLocalOK && len(localPaths) == 1 {
				if sameFilePath(localPaths[0], cleanedDest) {
					return cleanedDest, nil
				}
				if err := copyFileAtomic(localPaths[0], cleanedDest, 0); err != nil {
					return "", err
				}
				return cleanedDest, nil
			}
			if hasSynced && len(syncedFiles) > 0 {
				sf := syncedFiles[0]
				f, ok := formatByUTI[sf.UTI]
				if !ok {
					return "", errors.New("文件同步载荷缺失")
				}
				if err := s.exportFormatToFile(ctx, f, cleanedDest, sf.ModTimeMs); err != nil {
					return "", err
				}
				return cleanedDest, nil
			}
			stagedSources, rErr := resolveAllStagedLocal()
			if rErr != nil || len(stagedSources) == 0 {
				if rErr != nil {
					return "", rErr
				}
				return "", errors.New("未找到可导出的文件内容")
			}
			if sameFilePath(stagedSources[0], cleanedDest) {
				return cleanedDest, nil
			}
			if err := copyFileAtomic(stagedSources[0], cleanedDest, 0); err != nil {
				return "", err
			}
			return cleanedDest, nil
		}

		// SaveAsDirectory: 导出多文件或本地文件夹到目标目录（自动避让已有同名文件防覆盖）
		if err := os.MkdirAll(cleanedDest, 0o755); err != nil {
			return "", err
		}
		if directLocalOK {
			for _, src := range localPaths {
				st, statErr := os.Stat(src)
				if statErr != nil {
					return "", statErr
				}
				target := uniquePathInDirectory(cleanedDest, filepath.Base(src))
				if st.IsDir() {
					if err := copyDirectorySafe(src, target); err != nil {
						return "", err
					}
				} else {
					if err := copyFileAtomic(src, target, st.ModTime().UnixMilli()); err != nil {
						return "", err
					}
				}
			}
			return cleanedDest, nil
		}
		if hasSynced && len(syncedFiles) > 0 {
			for _, sf := range syncedFiles {
				f, ok := formatByUTI[sf.UTI]
				if !ok {
					return "", fmt.Errorf("文件 %s 同步载荷缺失", sf.Name)
				}
				target := uniquePathInDirectory(cleanedDest, model.SanitizeFileName(sf.Name))
				if err := s.exportFormatToFile(ctx, f, target, sf.ModTimeMs); err != nil {
					return "", err
				}
			}
			return cleanedDest, nil
		}
		stagedSources, rErr := resolveAllStagedLocal()
		if rErr != nil || len(stagedSources) == 0 {
			if rErr != nil {
				return "", rErr
			}
			return "", errors.New("未找到可导出的文件内容")
		}
		for _, src := range stagedSources {
			st, statErr := os.Stat(src)
			if statErr != nil {
				return "", statErr
			}
			target := uniquePathInDirectory(cleanedDest, filepath.Base(src))
			if st.IsDir() {
				if err := copyDirectorySafe(src, target); err != nil {
					return "", err
				}
			} else {
				if err := copyFileAtomic(src, target, st.ModTime().UnixMilli()); err != nil {
					return "", err
				}
			}
		}
		return cleanedDest, nil

	default:
		return "", errors.New("当前记录类型不支持另存为")
	}
}

func (s *DefaultService) ResolveItemFilePaths(ctx context.Context, id string, fileIndex int) ([]string, error) {
	detail, formats, err := s.store.GetItemByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if detail.PrimaryType != model.TypeFile {
		return nil, errors.New("当前记录不是文件类型")
	}

	localPaths, _, syncedFiles, hasSynced, localStagedByIdx, containerStaged, formatByUTI, safeNames, totalCount :=
		s.buildFileAccessContext(ctx, detail, formats)
	if totalCount == 0 {
		return nil, errors.New("未找到关联的文件记录")
	}

	resolveAt := func(idx int) (string, error) {
		p, _, rErr := s.resolveFileEntryAt(
			ctx, detail, localPaths, syncedFiles, hasSynced,
			localStagedByIdx, containerStaged, formatByUTI, safeNames, idx, true,
		)
		if rErr != nil {
			return "", rErr
		}
		if abs, absErr := filepath.Abs(p); absErr == nil {
			return abs, nil
		}
		return filepath.Clean(p), nil
	}

	if fileIndex >= 0 {
		if fileIndex >= totalCount {
			return nil, errors.New("文件索引超出范围")
		}
		p, err := resolveAt(fileIndex)
		if err != nil {
			return nil, err
		}
		return []string{p}, nil
	}

	resolved := make([]string, 0, totalCount)
	var firstErr error
	for i := 0; i < totalCount; i++ {
		p, err := resolveAt(i)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		resolved = append(resolved, p)
	}
	if len(resolved) == 0 {
		if firstErr != nil {
			return nil, firstErr
		}
		return nil, errors.New("原本地文件已被移动或删除，且该记录未同步文件内容")
	}
	return resolved, nil
}

func (s *DefaultService) exportFormatToFile(ctx context.Context, f store.FormatRecord, destPath string, modTimeMs int64) error {
	if f.BlobHash != "" {
		if err := s.blobs.EnsureBlob(ctx, f.BlobHash); err != nil {
			return err
		}
		return copyFileAtomic(s.blobs.BlobPath(f.BlobHash), destPath, modTimeMs)
	}
	return writeBytesToFileAtomic(destPath, f.InlineData, modTimeMs)
}

func sameFilePath(a, b string) bool {
	ca := filepath.Clean(a)
	cb := filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(ca, cb)
	}
	if ia, err1 := os.Stat(ca); err1 == nil {
		if ib, err2 := os.Stat(cb); err2 == nil {
			return os.SameFile(ia, ib)
		}
	}
	return ca == cb
}

func uniquePathInDirectory(dir, rawBaseName string) string {
	safe := model.SanitizeFileName(rawBaseName)
	cand := filepath.Join(dir, safe)
	if _, err := os.Lstat(cand); errors.Is(err, os.ErrNotExist) {
		return cand
	}
	ext := filepath.Ext(safe)
	stem := strings.TrimSuffix(safe, ext)
	if strings.HasPrefix(safe, ".") && strings.Count(safe, ".") == 1 {
		stem = safe
		ext = ""
	}
	for seq := 2; ; seq++ {
		next := filepath.Join(dir, fmt.Sprintf("%s (%d)%s", stem, seq, ext))
		if _, err := os.Lstat(next); errors.Is(err, os.ErrNotExist) {
			return next
		}
	}
}

func writeBytesToFileAtomic(destPath string, data []byte, modTimeMs int64) error {
	dir := filepath.Dir(destPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".save-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	_ = os.Chmod(tmpName, 0o644)
	if modTimeMs > 0 {
		mt := time.UnixMilli(modTimeMs)
		_ = os.Chtimes(tmpName, mt, mt)
	}
	if err := os.Rename(tmpName, destPath); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

func copyFileAtomic(srcPath, destPath string, modTimeMs int64) error {
	src, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer src.Close()

	dir := filepath.Dir(destPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".save-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := io.Copy(tmp, src); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	_ = os.Chmod(tmpName, 0o644)
	if modTimeMs > 0 {
		mt := time.UnixMilli(modTimeMs)
		_ = os.Chtimes(tmpName, mt, mt)
	}
	if err := os.Rename(tmpName, destPath); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

func copyDirectorySafe(srcDir, dstDir string) error {
	absSrc, err := filepath.Abs(srcDir)
	if err != nil {
		return err
	}
	absDst, err := filepath.Abs(dstDir)
	if err != nil {
		return err
	}
	if rel, relErr := filepath.Rel(absSrc, absDst); relErr == nil && (rel == "." || (!strings.HasPrefix(rel, ".."+string(filepath.Separator)) && rel != "..")) {
		return errors.New("目标目录不能位于源文件夹内部")
	}
	return filepath.WalkDir(absSrc, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(absSrc, p)
		if err != nil {
			return err
		}
		target := filepath.Join(absDst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if d.Type()&os.ModeSymlink != 0 || !d.Type().IsRegular() {
			return nil
		}
		info, infoErr := d.Info()
		var modMs int64
		if infoErr == nil {
			modMs = info.ModTime().UnixMilli()
		}
		return copyFileAtomic(p, target, modMs)
	})
}

func (s *DefaultService) SetPinned(ctx context.Context, id string, pinned bool) error {
	if err := s.store.SetPinned(ctx, id, pinned, time.Now().UnixMilli()); err != nil {
		return err
	}
	s.emitChanged("updated", id)
	return nil
}

func (s *DefaultService) SetFavorite(ctx context.Context, id string, favorite bool) error {
	if err := s.store.SetFavorite(ctx, id, favorite, time.Now().UnixMilli()); err != nil {
		return err
	}
	s.emitChanged("updated", id)
	return nil
}

func (s *DefaultService) UpdateItemNote(ctx context.Context, id string, note string) (*model.ClipItemDetail, error) {
	trimmed := strings.TrimSpace(note)
	if utf8.RuneCountInString(trimmed) > model.MaxClipNoteRunes {
		runes := []rune(trimmed)
		trimmed = string(runes[:model.MaxClipNoteRunes])
	}
	if err := s.store.UpdateItemNote(ctx, id, trimmed, time.Now().UnixMilli()); err != nil {
		return nil, err
	}
	detail, err := s.GetItemDetail(ctx, id)
	if err != nil {
		return nil, err
	}
	s.emitChanged("updated", id)
	return detail, nil
}

func (s *DefaultService) DeleteItem(ctx context.Context, id string) error {
	if err := s.store.SoftDeleteItem(ctx, id, time.Now().UnixMilli()); err != nil {
		return err
	}
	s.emitChanged("deleted", id)
	return nil
}

func (s *DefaultService) DeleteItems(ctx context.Context, ids []string) error {
	cleanIDs := dedupNonEmptyIDs(ids)
	if len(cleanIDs) == 0 {
		return nil
	}
	nowMs := time.Now().UnixMilli()
	for _, id := range cleanIDs {
		if err := s.store.SoftDeleteItem(ctx, id, nowMs); err != nil {
			return err
		}
	}
	s.emitChanged("deleted", "")
	return nil
}

func (s *DefaultService) ClearUnprotectedHistory(ctx context.Context) (int64, error) {
	n, err := s.store.ClearUnprotectedHistory(ctx, time.Now().UnixMilli())
	if err != nil {
		return 0, err
	}
	s.emitChanged("deleted", "")
	return n, nil
}

func (s *DefaultService) ListCollections(ctx context.Context) ([]model.Collection, error) {
	return s.store.ListCollections(ctx)
}

func (s *DefaultService) CreateCollection(ctx context.Context, name string) (*model.Collection, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return nil, fmt.Errorf("collection name cannot be empty")
	}
	id, err := model.NewID()
	if err != nil {
		return nil, err
	}
	col, err := s.store.CreateCollection(ctx, id, trimmed, "folder", time.Now().UnixMilli())
	if err != nil {
		return nil, err
	}
	s.emitChanged("updated", "")
	return col, nil
}

func (s *DefaultService) RenameCollection(ctx context.Context, id, name string) error {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return fmt.Errorf("collection name cannot be empty")
	}
	if err := s.store.RenameCollection(ctx, id, trimmed, time.Now().UnixMilli()); err != nil {
		return err
	}
	s.emitChanged("updated", "")
	return nil
}

func (s *DefaultService) DeleteCollection(ctx context.Context, id string) error {
	if err := s.store.DeleteCollection(ctx, id, time.Now().UnixMilli()); err != nil {
		return err
	}
	s.emitChanged("updated", "")
	return nil
}

func (s *DefaultService) SetItemCollections(ctx context.Context, itemID string, collectionIDs []string) error {
	if err := s.store.SetItemCollections(ctx, itemID, collectionIDs, time.Now().UnixMilli()); err != nil {
		return err
	}
	s.emitChanged("updated", itemID)
	return nil
}

func (s *DefaultService) GetStorageStats(ctx context.Context) (*model.StorageStats, error) {
	st, err := s.store.GetStorageStats(ctx)
	if err != nil {
		return nil, err
	}
	bBytes, tBytes, _ := s.blobs.DirSizes()
	st.BlobsBytes = bBytes
	st.ThumbsBytes = tBytes
	return st, nil
}

func (s *DefaultService) ListRecentSourceApps(ctx context.Context) ([]model.SourceAppSummary, error) {
	return s.store.ListRecentSourceApps(ctx, 30)
}
