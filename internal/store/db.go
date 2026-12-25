package store

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"clipgear/pkg/model"
	"clipgear/pkg/syncproto"
)

type FormatRecord struct {
	UTIType    string
	ByteSize   int64
	InlineData []byte
	BlobHash   string
}

type UpsertRecord struct {
	ID            string
	ContentHash   string
	PrimaryType   model.PrimaryType
	PlainText     string
	CharCount     int
	ByteSize      int64
	PreviewMeta   string
	SourceAppID   string
	SourceAppName string
	DeviceID      string
	NowMs         int64
	Formats       []FormatRecord
}

type SyncBinding struct {
	BoundServerURL     string
	BoundUserID        string
	BoundUsername      string
	BoundDeviceID      string
	LastBoundServerURL string
	LastBoundUserID    string
	LastBoundUsername  string
	VaultEpoch         int
	KeyGen             int
	PendingFSRatchet   bool
	LastPulledSeq      int64
	LastSyncAt         int64
	PhraseReplayAfter  *int64
	InitialSyncDone    bool
}

type BlobCredential struct {
	BlobID  string
	BlobDEK []byte
}

type OutboxCandidate struct {
	Seq                int64
	EntityType         string
	EntityID           string
	UpdatedAt          int64
	DeletedAt          *int64
	ClipPayload        *syncproto.ClipItemPayload
	ColPayload         *syncproto.CollectionPayload
	LinkPayload        *syncproto.CollectionItemPayload
	PhraseGroupPayload *syncproto.PhraseGroupPayload
	PhraseSlotPayload  *syncproto.PhraseSlotPayload
	SettingsPayload    *syncproto.UserSettingsPayload
	ScratchNotePayload *syncproto.ScratchNotePayload
}

type RemoteDecodedEntity struct {
	ServerSeq       int64
	EntityType      string
	EntityID        string
	ClientUpdatedAt int64
	DeletedAt       *int64
	OriginDeviceID  string
	Clip            *syncproto.ClipItemPayload
	Col             *syncproto.CollectionPayload
	Link            *syncproto.CollectionItemPayload
	PhraseGroup     *syncproto.PhraseGroupPayload
	PhraseSlot      *syncproto.PhraseSlotPayload
	Settings        *syncproto.UserSettingsPayload
	ScratchNote     *syncproto.ScratchNotePayload
}

type RemoteBatchInput struct {
	LocalDeviceID string
	VaultEpoch    int
	NowMs         int64
	Entities      []RemoteDecodedEntity
}

type PendingThumbDownload struct {
	ItemID        string
	ImageBlobHash string
	ThumbPlainSHA string
	ThumbBlobID   string
}

type PendingBlobPrefetch struct {
	ItemID         string
	PrimaryType    model.PrimaryType
	TotalItemBytes int64
	PlainBlobSHA   string
	RemoteBlobID   string
	ByteSize       int64
}

type RelayCandidate struct {
	ItemID            string
	OriginDeviceID    string
	PrevLocalCopiedAt int64
	RemoteCopiedAt    int64
}

type ApplyRemoteResult struct {
	Changed             bool
	PhrasesChanged      bool
	ScratchNotesChanged bool
	AppliedSettings     *syncproto.UserSettingsPayload
	Thumbs            []PendingThumbDownload
	Prefetches        []PendingBlobPrefetch
	SyncedFileItemIDs []string
	LatestRelay       *RelayCandidate
}

type Store interface {
	UpsertClipItem(ctx context.Context, rec UpsertRecord) (itemID string, isDuplicate bool, err error)
	UpdateThumbReady(ctx context.Context, itemID string, previewMetaJSON string) error
	MarkRemoteThumbReady(ctx context.Context, itemID string) error
	ListItems(ctx context.Context, q model.ListQuery, todayStartMs int64) (*model.ListResult, error)
	LocateItem(ctx context.Context, id string, windowSize int) (*model.LocateResult, error)
	GetItemByID(ctx context.Context, id string) (*model.ClipItemDetail, []FormatRecord, error)
	UpdateItemText(ctx context.Context, id string, newText string, newHash string, newType model.PrimaryType, newMeta string, newFormat FormatRecord, nowMs int64) (survivingID string, err error)
	SetPinned(ctx context.Context, id string, pinned bool, nowMs int64) error
	SetFavorite(ctx context.Context, id string, favorite bool, nowMs int64) error
	UpdateItemNote(ctx context.Context, id string, note string, nowMs int64) error
	TouchCopiedAt(ctx context.Context, id string, nowMs int64) error
	SoftDeleteItem(ctx context.Context, id string, nowMs int64) error
	ClearUnprotectedHistory(ctx context.Context, nowMs int64) (deletedCount int64, err error)

	ListCollections(ctx context.Context) ([]model.Collection, error)
	CreateCollection(ctx context.Context, id, name, icon string, nowMs int64) (*model.Collection, error)
	RenameCollection(ctx context.Context, id, name string, nowMs int64) error
	DeleteCollection(ctx context.Context, id string, nowMs int64) error
	SetItemCollections(ctx context.Context, itemID string, collectionIDs []string, nowMs int64) error

	ListPhraseGroups(ctx context.Context) ([]model.PhraseGroup, error)
	GetPhraseSlotContent(ctx context.Context, groupID string, slotNum int) (string, error)
	CreatePhraseGroup(ctx context.Context, id, name string, nowMs int64) (*model.PhraseGroup, error)
	RenamePhraseGroup(ctx context.Context, id, name string, nowMs int64) error
	ReorderPhraseGroups(ctx context.Context, orderedIDs []string, nowMs int64) error
	DeletePhraseGroup(ctx context.Context, id string, nowMs int64) error
	UpsertPhraseSlot(ctx context.Context, groupID string, slotNum int, title, content string, nowMs int64, observed ...model.PhraseSlot) (*model.PhraseSlot, error)
	ClearPhraseSlot(ctx context.Context, groupID string, slotNum int, nowMs int64) error
	SwapPhraseSlots(ctx context.Context, groupID string, slotA, slotB int, nowMs int64) error

	ListScratchNotes(ctx context.Context) ([]model.ScratchNote, error)
	CreateScratchNote(ctx context.Context, id, title, content string, nowMs int64) (*model.ScratchNote, error)
	UpdateScratchNote(ctx context.Context, id, title, content string, nowMs int64) (*model.ScratchNote, error)
	ReorderScratchNotes(ctx context.Context, orderedIDs []string, nowMs int64) error
	DeleteScratchNote(ctx context.Context, id string, nowMs int64) error

	RecordLocalSettingsChange(ctx context.Context, osKey string, common syncproto.CommonSyncedSettings, osPart syncproto.OSSpecificSettings, enqueueIfBound bool, nowMs int64) error
	SeedInitialSettingsIfUnset(ctx context.Context, osKey string, common syncproto.CommonSyncedSettings, osPart syncproto.OSSpecificSettings, enqueueIfBound bool, nowMs int64) error
	GetStoredUserSettings(ctx context.Context) (*syncproto.UserSettingsPayload, int64, error)

	BindSyncAccount(ctx context.Context, serverURL, userID, username, deviceID string, epoch int, nowMs int64) error
	UpdateSyncServerURL(ctx context.Context, serverURL string) error
	GetSyncBinding(ctx context.Context) (*SyncBinding, error)
	ClearSyncBinding(ctx context.Context) error
	ResetLocalDataForAccountSwitch(ctx context.Context) error
	ResetForNewVaultEpoch(ctx context.Context, newEpoch int, nowMs int64) error
	SetPhraseReplayAfter(ctx context.Context, after *int64) error
	SetSyncCursor(ctx context.Context, pulledSeq int64, syncAtMs int64, initialDone bool) error
	MaxLocalDeviceCopiedAt(ctx context.Context, localDeviceID string) (int64, error)
	CountOutbox(ctx context.Context) (int64, error)
	ListOutboxCandidates(ctx context.Context, limit int, nowMs int64) ([]OutboxCandidate, error)
	AckOutboxItem(ctx context.Context, seq int64, entityType, entityID string) error
	FilterUnsyncedBlobs(ctx context.Context, vaultEpoch int, blobIDs []string) ([]string, error)
	MarkBlobsSynced(ctx context.Context, vaultEpoch int, blobIDs []string, nowMs int64) error
	UnmarkBlobsSynced(ctx context.Context, blobIDs []string) error
	SetSyncKeyGen(ctx context.Context, keyGen int, clearPendingRatchet bool) error
	MarkPendingFSRatchet(ctx context.Context) error
	GetOrCreateBlobCredential(ctx context.Context, vaultEpoch int, kind, plainSHA string) (BlobCredential, error)
	GetBlobCredential(ctx context.Context, vaultEpoch int, kind, plainSHA string) (BlobCredential, bool, error)
	PurgeUnreferencedBlobKeys(ctx context.Context, vaultEpoch int) error
	ApplyRemoteBatch(ctx context.Context, input RemoteBatchInput) (*ApplyRemoteResult, error)
	FinalizeSnapshotReconciliation(ctx context.Context, prevLastSyncAt int64, aliveClipIDs, aliveColIDs, aliveLinkIDs map[string]struct{}, nowMs int64) (changed bool, err error)
	FinalizePhraseSnapshotReconciliation(ctx context.Context, prevLastSyncAt int64, aliveGroupIDs, aliveSlotIDs map[string]struct{}, nowMs int64) (changed bool, err error)
	FinalizeScratchNoteSnapshotReconciliation(ctx context.Context, prevLastSyncAt int64, aliveNoteIDs map[string]struct{}, nowMs int64) (changed bool, err error)

	ListRecentSourceApps(ctx context.Context, limit int) ([]model.SourceAppSummary, error)
	GetStorageStats(ctx context.Context) (*model.StorageStats, error)
	ListActiveFileItemIDs(ctx context.Context) (map[string]struct{}, error)
	RunRetentionAndPurge(ctx context.Context, retentionDays int, maxItems int, tombstoneTTLms int64, nowMs int64) (referencedBlobs map[string]struct{}, err error)
	BulkInsertBenchmarkItems(ctx context.Context, items []UpsertRecord) error
	DeleteBenchmarkItems(ctx context.Context) (deletedCount int64, err error)
	Vacuum(ctx context.Context) error
	Close() error
}

// ClipboardEchoSuppressor 记录近期由自动接力（AutoRelay）、主动粘贴或跨端同步落地的内容指纹，
// 用于拦截第三方远控/跨端剪贴板软件（不识别私有 self-write 标记）改名回写引起的乒乓回环。
type ClipboardEchoSuppressor interface {
	RecordClipboardEcho(keys []string, ttl time.Duration)
	ShouldSuppressClipboardEcho(keys []string) bool
}

// ActivePhraseMatcher 查询指定文本是否已作为活跃快捷短语存于任一未删除分组槽位中，
// 用于防止快捷短语经跨端远控剪贴板（剥离自写与瞬态标记）回写后污染剪贴板历史。
type ActivePhraseMatcher interface {
	HasActivePhraseContent(ctx context.Context, content string) (bool, error)
}

type SQLiteStore struct {
	dbPath      string
	writeDB     *sql.DB
	readDB      *sql.DB
	echoMu      sync.Mutex
	echoExpires map[string]int64
}

func buildDSN(dbPath string, queryOnly bool) string {
	q := url.Values{}
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "synchronous(NORMAL)")
	q.Add("_pragma", "foreign_keys(1)")
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "temp_store(MEMORY)")
	q.Add("_pragma", "cache_size(-20000)")
	if queryOnly {
		q.Add("_pragma", "query_only(1)")
	}
	u := url.URL{
		Scheme:   "file",
		OmitHost: true,
		Path:     filepath.ToSlash(dbPath),
		RawQuery: q.Encode(),
	}
	return u.String()
}

func OpenSQLiteStore(dbPath string) (*SQLiteStore, error) {
	if dbPath != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
			return nil, fmt.Errorf("create sqlite parent dir: %w", err)
		}
	}

	writeDB, err := sql.Open("sqlite", buildDSN(dbPath, false))
	if err != nil {
		return nil, fmt.Errorf("open write sqlite: %w", err)
	}
	writeDB.SetMaxOpenConns(1)
	writeDB.SetMaxIdleConns(1)

	if _, err := writeDB.Exec(schemaDDL); err != nil {
		_ = writeDB.Close()
		return nil, fmt.Errorf("apply schema DDL: %w", err)
	}
	if err := ensureSchemaMigrations(writeDB); err != nil {
		_ = writeDB.Close()
		return nil, fmt.Errorf("apply schema migrations: %w", err)
	}

	readDB, err := sql.Open("sqlite", buildDSN(dbPath, true))
	if err != nil {
		_ = writeDB.Close()
		return nil, fmt.Errorf("open read sqlite: %w", err)
	}
	readDB.SetMaxOpenConns(4)
	readDB.SetMaxIdleConns(4)

	if err := readDB.Ping(); err != nil {
		_ = readDB.Close()
		_ = writeDB.Close()
		return nil, fmt.Errorf("ping read sqlite: %w", err)
	}

	return &SQLiteStore{
		dbPath:  dbPath,
		writeDB: writeDB,
		readDB:  readDB,
	}, nil
}

func (s *SQLiteStore) Vacuum(ctx context.Context) error {
	_, err := s.writeDB.ExecContext(ctx, `VACUUM`)
	return err
}

func (s *SQLiteStore) Close() error {
	err1 := s.readDB.Close()
	err2 := s.writeDB.Close()
	if err1 != nil {
		return err1
	}
	return err2
}

func (s *SQLiteStore) RecordClipboardEcho(keys []string, ttl time.Duration) {
	if len(keys) == 0 || ttl <= 0 {
		return
	}
	nowMs := time.Now().UnixMilli()
	expMs := nowMs + ttl.Milliseconds()

	s.echoMu.Lock()
	defer s.echoMu.Unlock()
	if s.echoExpires == nil {
		s.echoExpires = make(map[string]int64, len(keys)*2)
	}
	for k, until := range s.echoExpires {
		if until <= nowMs {
			delete(s.echoExpires, k)
		}
	}
	for _, k := range keys {
		if k == "" {
			continue
		}
		if prev, ok := s.echoExpires[k]; !ok || expMs > prev {
			s.echoExpires[k] = expMs
		}
	}
}

func (s *SQLiteStore) ShouldSuppressClipboardEcho(keys []string) bool {
	if len(keys) == 0 {
		return false
	}
	nowMs := time.Now().UnixMilli()

	s.echoMu.Lock()
	defer s.echoMu.Unlock()
	if len(s.echoExpires) == 0 {
		return false
	}
	matched := false
	for k, until := range s.echoExpires {
		if until <= nowMs {
			delete(s.echoExpires, k)
		}
	}
	for _, k := range keys {
		if k == "" {
			continue
		}
		if until, ok := s.echoExpires[k]; ok && until > nowMs {
			matched = true
			break
		}
	}
	return matched
}
