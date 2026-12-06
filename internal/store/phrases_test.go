package store_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"clipgear/internal/store"
	"clipgear/pkg/model"
	"clipgear/pkg/syncproto"
)

func TestPhraseGroupsAndSlots_CRUDAndSwap(t *testing.T) {
	ctx := context.Background()
	st, err := store.OpenSQLiteStore(filepath.Join(t.TempDir(), "phrases.db"))
	if err != nil {
		t.Fatalf("OpenSQLiteStore() error = %v", err)
	}
	defer st.Close()

	// 1. 初始自动生成确定性默认分组及 1~10 空槽位
	groups, err := st.ListPhraseGroups(ctx)
	if err != nil {
		t.Fatalf("ListPhraseGroups() error = %v", err)
	}
	if len(groups) != 1 || groups[0].ID != model.DefaultPhraseGroupID || len(groups[0].Slots) != 10 {
		t.Fatalf("expected 1 default group with 10 slots, got %+v", groups)
	}
	for i := 0; i < 10; i++ {
		if groups[0].Slots[i].SlotNum != i+1 || groups[0].Slots[i].Content != "" {
			t.Fatalf("unexpected slot[%d]: %+v", i, groups[0].Slots[i])
		}
	}

	// 2. 绑定云同步账号后编辑槽位，应同时激活默认分组入队 + 槽位入队
	if err := st.BindSyncAccount(ctx, "https://sync.example.com", "u-1", "alice", "dev-mac", 1, 1000); err != nil {
		t.Fatalf("BindSyncAccount() error = %v", err)
	}
	if _, err := st.UpsertPhraseSlot(ctx, model.DefaultPhraseGroupID, 1, "继续执行", "继续，按你的方案直接改，改完跑单测", 1100); err != nil {
		t.Fatalf("UpsertPhraseSlot(1) error = %v", err)
	}
	if _, err := st.UpsertPhraseSlot(ctx, model.DefaultPhraseGroupID, 10, "检查状态", "先跑 git status 看下当前工作区", 1200); err != nil {
		t.Fatalf("UpsertPhraseSlot(10) error = %v", err)
	}

	groups, err = st.ListPhraseGroups(ctx)
	if err != nil {
		t.Fatalf("ListPhraseGroups() error = %v", err)
	}
	if groups[0].Slots[0].Title != "继续执行" || groups[0].Slots[9].Title != "检查状态" || groups[0].Slots[5].Content != "" {
		t.Fatalf("unexpected slots after upsert: %+v", groups[0].Slots)
	}

	// 3. 互换有内容槽位 1 与空槽位 3，再互换槽位 3 与有内容槽位 10
	if err := st.SwapPhraseSlots(ctx, model.DefaultPhraseGroupID, 1, 3, 1300); err != nil {
		t.Fatalf("SwapPhraseSlots(1,3) error = %v", err)
	}
	groups, _ = st.ListPhraseGroups(ctx)
	if groups[0].Slots[0].Content != "" || groups[0].Slots[2].Title != "继续执行" {
		t.Fatalf("expected slot 1 cleared and slot 3 populated, got s1=%+v s3=%+v", groups[0].Slots[0], groups[0].Slots[2])
	}

	if err := st.SwapPhraseSlots(ctx, model.DefaultPhraseGroupID, 3, 10, 1400); err != nil {
		t.Fatalf("SwapPhraseSlots(3,10) error = %v", err)
	}
	groups, _ = st.ListPhraseGroups(ctx)
	if groups[0].Slots[2].Title != "检查状态" || groups[0].Slots[9].Title != "继续执行" {
		t.Fatalf("expected slot 3 and 10 swapped, got s3=%+v s10=%+v", groups[0].Slots[2], groups[0].Slots[9])
	}

	// 4. 新建分组、重命名、重排序与删除
	g2, err := st.CreatePhraseGroup(ctx, "grp-review", "Code Review", 1500)
	if err != nil {
		t.Fatalf("CreatePhraseGroup() error = %v", err)
	}
	if _, err := st.UpsertPhraseSlot(ctx, g2.ID, 2, "Diff审查", "检查 git diff 中的潜在并发问题", 1600); err != nil {
		t.Fatalf("UpsertPhraseSlot(g2,2) error = %v", err)
	}
	if err := st.ReorderPhraseGroups(ctx, []string{g2.ID, model.DefaultPhraseGroupID}, 1700); err != nil {
		t.Fatalf("ReorderPhraseGroups() error = %v", err)
	}
	groups, _ = st.ListPhraseGroups(ctx)
	if len(groups) != 2 || groups[0].ID != g2.ID || groups[1].ID != model.DefaultPhraseGroupID {
		t.Fatalf("unexpected group order: %+v", groups)
	}

	if err := st.DeletePhraseGroup(ctx, g2.ID, 1800); err != nil {
		t.Fatalf("DeletePhraseGroup() error = %v", err)
	}
	groups, _ = st.ListPhraseGroups(ctx)
	if len(groups) != 1 || groups[0].ID != model.DefaultPhraseGroupID {
		t.Fatalf("expected g2 deleted, got %+v", groups)
	}

	cands, err := st.ListOutboxCandidates(ctx, 50, 2000)
	if err != nil {
		t.Fatalf("ListOutboxCandidates() error = %v", err)
	}
	if len(cands) == 0 {
		t.Fatal("expected outbox candidates for phrase mutations")
	}
}

func TestPhraseAndUserSettings_RemoteLWWMerge(t *testing.T) {
	ctx := context.Background()
	st, err := store.OpenSQLiteStore(filepath.Join(t.TempDir(), "sync_phrases.db"))
	if err != nil {
		t.Fatalf("OpenSQLiteStore() error = %v", err)
	}
	defer st.Close()

	if err := st.BindSyncAccount(ctx, "https://sync.example.com", "u-1", "alice", "dev-mac", 1, 1000); err != nil {
		t.Fatalf("BindSyncAccount() error = %v", err)
	}

	// 本地先在 macOS 记录一次设置变更
	err = st.RecordLocalSettingsChange(
		ctx,
		"darwin",
		syncproto.CommonSyncedSettings{Theme: "light", PopupPosition: "tray", MaxBlobSizeMB: 50, MaxTextSizeMB: 5},
		syncproto.OSSpecificSettings{GlobalShortcut: "Shift+Super+V", QuickPhraseShortcut: "Shift+Super+K"},
		true,
		1500,
	)
	if err != nil {
		t.Fatalf("RecordLocalSettingsChange() error = %v", err)
	}

	// 远端 Windows 推来更新时间戳 (2000) 的设置（携带 windows 分支与已有 darwin 分支）以及快捷短语
	res, err := st.ApplyRemoteBatch(ctx, store.RemoteBatchInput{
		LocalDeviceID: "dev-mac",
		VaultEpoch:    1,
		NowMs:         2100,
		Entities: []store.RemoteDecodedEntity{
			{
				ServerSeq:       10,
				EntityType:      syncproto.EntityTypePhraseGroup,
				EntityID:        "grp-vibe",
				ClientUpdatedAt: 2000,
				OriginDeviceID:  "dev-win",
				PhraseGroup: &syncproto.PhraseGroupPayload{
					ID:        "grp-vibe",
					Name:      "Vibe 工作流",
					SortOrder: 1,
					CreatedAt: 1900,
				},
			},
			{
				ServerSeq:       11,
				EntityType:      syncproto.EntityTypePhraseSlot,
				EntityID:        "grp-vibe:1",
				ClientUpdatedAt: 2000,
				OriginDeviceID:  "dev-win",
				PhraseSlot: &syncproto.PhraseSlotPayload{
					GroupID:   "grp-vibe",
					SlotNum:   1,
					Title:     "直接开干",
					Content:   "按方案执行并补齐测试",
					CreatedAt: 1950,
				},
			},
			{
				ServerSeq:       12,
				EntityType:      syncproto.EntityTypeUserSettings,
				EntityID:        syncproto.UserSettingsEntityID,
				ClientUpdatedAt: 2000,
				OriginDeviceID:  "dev-win",
				Settings: &syncproto.UserSettingsPayload{
					Common: syncproto.CommonSyncedSettings{
						Theme:         "dark",
						PopupPosition: "cursor",
						MaxBlobSizeMB: 50,
						MaxTextSizeMB: 5,
					},
					ByOS: map[string]syncproto.OSSpecificSettings{
						"windows": {
							GlobalShortcut:      "Alt+Shift+V",
							QuickPhraseShortcut: "Alt+Shift+P",
						},
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("ApplyRemoteBatch() error = %v", err)
	}
	if !res.PhrasesChanged || res.AppliedSettings == nil || res.AppliedSettings.Common.Theme != "dark" {
		t.Fatalf("expected PhrasesChanged=true and AppliedSettings.Theme=dark, got %+v", res)
	}

	// 随后本地 macOS 修改 Theme -> system，应自动保留云端传来的 windows 快捷键分支不丢失
	if err := st.RecordLocalSettingsChange(
		ctx,
		"darwin",
		syncproto.CommonSyncedSettings{Theme: "system", PopupPosition: "cursor", MaxBlobSizeMB: 50, MaxTextSizeMB: 5},
		syncproto.OSSpecificSettings{GlobalShortcut: "Shift+Super+V", QuickPhraseShortcut: "Shift+Super+J"},
		true,
		2500,
	); err != nil {
		t.Fatalf("RecordLocalSettingsChange(2) error = %v", err)
	}

	stored, updatedAt, err := st.GetStoredUserSettings(ctx)
	if err != nil {
		t.Fatalf("GetStoredUserSettings() error = %v", err)
	}
	if updatedAt != 2500 || stored == nil {
		t.Fatalf("unexpected stored settings: updatedAt=%d stored=%+v", updatedAt, stored)
	}
	if stored.ByOS["windows"].QuickPhraseShortcut != "Alt+Shift+P" || stored.ByOS["darwin"].QuickPhraseShortcut != "Shift+Super+J" {
		t.Fatalf("expected both windows and darwin branches preserved, got %+v", stored.ByOS)
	}
}

func TestPhraseSlotConflictReplayAndEditor(t *testing.T) {
	ctx := t.Context()
	st, err := store.OpenSQLiteStore(filepath.Join(t.TempDir(), "phrases.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	groups, err := st.ListPhraseGroups(ctx)
	if err != nil {
		t.Fatal(err)
	}
	empty := groups[0].Slots[0]
	if err := st.BindSyncAccount(ctx, "https://example.test", "u", "user", "B", 1, 50); err != nil {
		t.Fatal(err)
	}
	local, err := st.UpsertPhraseSlot(ctx, empty.GroupID, 1, "", "B's draft", 100, empty)
	if err != nil {
		t.Fatal(err)
	}
	remote := store.RemoteDecodedEntity{
		EntityType: syncproto.EntityTypePhraseSlot, EntityID: "default:1", ClientUpdatedAt: 100, OriginDeviceID: "A",
		PhraseSlot: &syncproto.PhraseSlotPayload{GroupID: "default", SlotNum: 1, Content: "A's independent entry", CreatedAt: 100, EntryID: "first-A"},
	}
	apply := func() {
		t.Helper()
		_, err := st.ApplyRemoteBatch(ctx, store.RemoteBatchInput{LocalDeviceID: "B", Entities: []store.RemoteDecodedEntity{remote}})
		if err != nil {
			t.Fatal(err)
		}
	}
	apply() // equal timestamp, B wins the tie
	apply()
	groups, err = st.ListPhraseGroups(ctx)
	if err != nil || len(groups) != 2 || groups[0].Slots[0].Content != local.Content || groups[1].Slots[0].Content != remote.PhraseSlot.Content {
		t.Fatalf("expected one accessible copy: %+v %v", groups, err)
	}
	if err := st.DeletePhraseGroup(ctx, groups[1].ID, 101); err != nil {
		t.Fatal(err)
	}
	apply()
	groups, err = st.ListPhraseGroups(ctx)
	if err != nil || len(groups) != 1 {
		t.Fatalf("deleted recovery group returned: %+v %v", groups, err)
	}

	// A sequential edit of the winning phrase retains its identity even when
	// the two devices' wall clocks and the previous update timestamp match.
	cands, err := st.ListOutboxCandidates(ctx, 20, 110)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cands {
		if c.EntityID == remote.EntityID && c.PhraseSlotPayload != nil {
			remote.PhraseSlot.EntryID = c.PhraseSlotPayload.EntryID
		}
	}
	if remote.PhraseSlot.EntryID == "first-A" || remote.PhraseSlot.EntryID == "" {
		t.Fatal("missing stable slot identity")
	}
	remote.OriginDeviceID = "Z"
	remote.PhraseSlot.Content = "edit of B's draft"
	apply()
	for _, observed := range []model.PhraseSlot{empty, *local} {
		_, err := st.UpsertPhraseSlot(ctx, empty.GroupID, 1, "", "stale editor", 130, observed)
		if !errors.Is(err, store.ErrPhraseSlotChanged) {
			t.Fatalf("stale save: %v", err)
		}
	}
	groups, err = st.ListPhraseGroups(ctx)
	if err != nil || len(groups) != 1 || groups[0].Slots[0].Content != remote.PhraseSlot.Content {
		t.Fatalf("sequential edit: %+v %v", groups, err)
	}
	if err := st.ClearPhraseSlot(ctx, empty.GroupID, 1, 140); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertPhraseSlot(ctx, empty.GroupID, 1, "", "deliberate replacement", 150, empty); err != nil {
		t.Fatal(err)
	}
	apply() // re-delivery of the version explicitly cleared must not archive it
	groups, err = st.ListPhraseGroups(ctx)
	if err != nil || len(groups) != 1 || groups[0].Slots[0].Content != "deliberate replacement" {
		t.Fatalf("stale replay after clear: %+v %v", groups, err)
	}
}
