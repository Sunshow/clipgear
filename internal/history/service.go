package history

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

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
	GetItemDetail(ctx context.Context, id string) (*model.ClipItemDetail, error)
	UpdateItemText(ctx context.Context, id string, newText string) (*model.ClipItemDetail, error)
	EnsureItemBlobs(ctx context.Context, id string, mode model.PasteMode) error
	PasteItem(ctx context.Context, id string, mode model.PasteMode) error
	SetPinned(ctx context.Context, id string, pinned bool) error
	DeleteItem(ctx context.Context, id string) error
	ClearUnprotectedHistory(ctx context.Context) (int64, error)

	ListCollections(ctx context.Context) ([]model.Collection, error)
	CreateCollection(ctx context.Context, name string) (*model.Collection, error)
	RenameCollection(ctx context.Context, id, name string) error
	DeleteCollection(ctx context.Context, id string) error
	SetItemCollections(ctx context.Context, itemID string, collectionIDs []string) error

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
	cfgMgr       config.Manager
	store        store.Store
	blobs        blob.Manager
	clipboard    platform.ClipboardProvider
	appDetect    platform.AppDetector
	win          platform.WindowIntegration
	events       EventEmitter
	blobMu       sync.RWMutex
	bgWg         sync.WaitGroup
	thumbCh      chan thumbJob
	iconInFlight sync.Map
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
		cfgMgr:    cfgMgr,
		store:     st,
		blobs:     blobs,
		clipboard: clipboard,
		appDetect: appDetect,
		win:       win,
		events:    events,
		thumbCh:   make(chan thumbJob, 64),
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
		return store.FormatRecord{
			UTIType:    uti,
			ByteSize:   int64(len(data)),
			InlineData: data,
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

func (s *DefaultService) Ingest(ctx context.Context, p capture.IngestPayload) error {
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
	var rawFileJSON []byte
	if p.PrimaryType == model.TypeFile {
		normFiles = model.NormalizeFilePaths(p.FileURLs)
		if len(normFiles) > 0 {
			if plainText == "" {
				plainText = strings.Join(normFiles, "\n")
			}
			if _, ok := metaMap["count"]; !ok {
				metaMap["count"] = len(normFiles)
			}
			if _, ok := metaMap["firstName"]; !ok {
				metaMap["firstName"] = filepath.Base(normFiles[0])
			}
			if _, ok := metaMap["firstPath"]; !ok {
				metaMap["firstPath"] = normFiles[0]
			}
			_, isDir := statWithTimeout(normFiles[0], 150*time.Millisecond)
			metaMap["isDir"] = isDir
		}
		rawFileJSON, err = json.Marshal(normFiles)
		if err != nil {
			return err
		}
	}

	var savedID string
	needsThumb := false
	storeFailed := false

	err = func() error {
		s.blobMu.RLock()
		defer s.blobMu.RUnlock()

		var contentHash string
		var byteSize int64
		var formats []store.FormatRecord

		switch p.PrimaryType {
		case model.TypeImage:
			imgMeta, imgErr := s.blobs.SaveNormalizedImage(p.RawImageBytes)
			if imgErr != nil {
				return fmt.Errorf("normalize image: %w", imgErr)
			}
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
			contentHash = model.HashFiles(normFiles)
			rec, fmtErr := s.makeFormatRecord("public.file-url", rawFileJSON)
			if fmtErr != nil {
				return fmtErr
			}
			byteSize = rec.ByteSize
			formats = []store.FormatRecord{rec}

		default:
			contentHash = model.HashText(plainText)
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
		return nil
	}()
	if err != nil {
		if storeFailed && s.events != nil {
			s.events.Emit("app:toast", map[string]any{"level": "error", "message": "写入剪贴板历史失败: " + err.Error()})
		}
		return err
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

func statWithTimeout(path string, timeout time.Duration) (exists bool, isDir bool) {
	type res struct {
		exists bool
		isDir  bool
	}
	ch := make(chan res, 1)
	go func() {
		st, err := os.Stat(path)
		if err != nil {
			ch <- res{exists: false}
			return
		}
		ch <- res{exists: true, isDir: st.IsDir()}
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case r := <-ch:
		return r.exists, r.isDir
	case <-timer.C:
		return false, false
	}
}

func (s *DefaultService) GetItemDetail(ctx context.Context, id string) (*model.ClipItemDetail, error) {
	detail, formats, err := s.store.GetItemByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if detail.PrimaryType == model.TypeFile {
		var paths []string
		for _, f := range formats {
			if f.UTIType == "public.file-url" {
				if raw, err := s.readFormatBytes(ctx, f); err == nil {
					_ = json.Unmarshal(raw, &paths)
				}
			}
		}
		if len(paths) == 0 && detail.PlainText != "" {
			paths = strings.Split(detail.PlainText, "\n")
		}
		cleanPaths := make([]string, 0, len(paths))
		for _, p := range paths {
			if p != "" {
				cleanPaths = append(cleanPaths, p)
			}
		}
		entries := make([]model.FileEntryStatus, len(cleanPaths))
		var wg sync.WaitGroup
		for idx, p := range cleanPaths {
			wg.Add(1)
			go func(i int, targetPath string) {
				defer wg.Done()
				ex, dir := statWithTimeout(targetPath, 200*time.Millisecond)
				entries[i] = model.FileEntryStatus{
					Path:   targetPath,
					Name:   filepath.Base(targetPath),
					IsDir:  dir,
					Exists: ex,
				}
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
	seen := make(map[string]struct{}, len(formats))
	for _, f := range formats {
		if detail.PrimaryType == model.TypeFile && f.UTIType != "public.file-url" {
			continue
		}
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

func (s *DefaultService) PasteItem(ctx context.Context, id string, mode model.PasteMode) error {
	detail, formats, err := s.store.GetItemByID(ctx, id)
	if err != nil {
		return err
	}

	if mode == model.PastePlainText {
		err = s.clipboard.WriteFormats([]platform.FormatData{
			{UTI: "public.utf8-plain-text", Bytes: []byte(detail.PlainText)},
		}, nil, true)
	} else if detail.PrimaryType == model.TypeFile {
		var fileURLs []string
		for _, f := range formats {
			if f.UTIType == "public.file-url" {
				raw, readErr := s.readFormatBytes(ctx, f)
				if readErr != nil {
					return readErr
				}
				if unmarshalErr := json.Unmarshal(raw, &fileURLs); unmarshalErr != nil {
					return unmarshalErr
				}
			}
		}
		err = s.clipboard.WriteFormats(nil, fileURLs, true)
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

func (s *DefaultService) SetPinned(ctx context.Context, id string, pinned bool) error {
	if err := s.store.SetPinned(ctx, id, pinned, time.Now().UnixMilli()); err != nil {
		return err
	}
	s.emitChanged("updated", id)
	return nil
}

func (s *DefaultService) DeleteItem(ctx context.Context, id string) error {
	if err := s.store.SoftDeleteItem(ctx, id, time.Now().UnixMilli()); err != nil {
		return err
	}
	s.emitChanged("deleted", id)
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
