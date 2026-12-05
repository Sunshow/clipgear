package history_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"clipgear/internal/blob"
	"clipgear/internal/capture"
	"clipgear/internal/config"
	"clipgear/internal/history"
	"clipgear/internal/platform"
	"clipgear/internal/store"
	"clipgear/pkg/model"
)

func TestPastePhrase_AutoSubmit_OptionPasteOnly_AndClipboardRestore(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	cfgMgr, err := config.NewFileManager(filepath.Join(tmp, "config.json"))
	if err != nil {
		t.Fatalf("NewFileManager: %v", err)
	}
	blobs, err := blob.NewFSManager(
		filepath.Join(tmp, "blobs"),
		filepath.Join(tmp, "thumbs"),
		filepath.Join(tmp, "icons"),
	)
	if err != nil {
		t.Fatalf("NewFSManager: %v", err)
	}
	st, err := store.OpenSQLiteStore(filepath.Join(tmp, "clipgear.db"))
	if err != nil {
		t.Fatalf("OpenSQLiteStore: %v", err)
	}
	defer st.Close()

	mockPlat := platform.NewMockPlatform()
	svc := history.NewService(cfgMgr, st, blobs, mockPlat, mockPlat, mockPlat, nil)
	svc.SetPhraseRestoreDelayForTest(25 * time.Millisecond)

	// 先往剪贴板放一段用户原本复制的报错代码
	mockPlat.PushSnapshot(platform.RawSnapshot{
		ChangeCount: 10,
		Formats: []platform.FormatData{
			{UTI: "public.utf8-plain-text", Bytes: []byte("panic: nil pointer dereference")},
		},
	})

	groups, err := svc.ListPhraseGroups(ctx)
	if err != nil || len(groups) == 0 {
		t.Fatalf("ListPhraseGroups: %v", err)
	}
	grpID := groups[0].ID

	if _, err := svc.UpsertPhraseSlot(ctx, grpID, 1, "继续执行", "继续并跑单测"); err != nil {
		t.Fatalf("UpsertPhraseSlot: %v", err)
	}

	// 1. 默认触发：粘贴 + 自动回车提交，并在短暂延迟后恢复原剪贴板
	if err := svc.PastePhrase(ctx, grpID, 1, true); err != nil {
		t.Fatalf("PastePhrase(autoSubmit=true): %v", err)
	}
	if !mockPlat.SimulatedCmdV || !mockPlat.AutoSubmitted {
		t.Fatalf("expected SimulatedCmdV=true and AutoSubmitted=true, got cmdV=%v autoSubmit=%v", mockPlat.SimulatedCmdV, mockPlat.AutoSubmitted)
	}
	svc.Wait()

	restored, err := mockPlat.ReadCurrent()
	if err != nil || len(restored.Formats) == 0 || string(restored.Formats[0].Bytes) != "panic: nil pointer dereference" {
		t.Fatalf("expected original clipboard restored after PastePhrase, got %+v", restored)
	}

	// 2. 按住 Option 触发：仅粘贴不自动回车
	if err := svc.PastePhrase(ctx, grpID, 1, false); err != nil {
		t.Fatalf("PastePhrase(autoSubmit=false): %v", err)
	}
	if !mockPlat.SimulatedCmdV || mockPlat.AutoSubmitted {
		t.Fatalf("expected SimulatedCmdV=true and AutoSubmitted=false, got cmdV=%v autoSubmit=%v", mockPlat.SimulatedCmdV, mockPlat.AutoSubmitted)
	}
	svc.Wait()

	// 3. 若在还原窗口内外部产生了新的复制动作，绝不覆盖新复制内容
	svc.SetPhraseRestoreDelayForTest(60 * time.Millisecond)
	if err := svc.PastePhrase(ctx, grpID, 1, true); err != nil {
		t.Fatalf("PastePhrase(race check): %v", err)
	}
	mockPlat.PushSnapshot(platform.RawSnapshot{
		ChangeCount: 999,
		Formats: []platform.FormatData{
			{UTI: "public.utf8-plain-text", Bytes: []byte("brand new user copy")},
		},
	})
	svc.Wait()

	afterNewCopy, _ := mockPlat.ReadCurrent()
	if len(afterNewCopy.Formats) == 0 || string(afterNewCopy.Formats[0].Bytes) != "brand new user copy" {
		t.Fatalf("expected newer user clipboard preserved, got %+v", afterNewCopy)
	}

	// 4. 从剪贴板历史一键存入快捷短语槽位
	if err := svc.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeText,
		PlainText:   "请帮我全面审查当前分支的改动",
		PreviewMeta: map[string]any{},
	}); err != nil {
		t.Fatalf("Ingest: %v", err)
	}
	listRes, err := svc.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Limit: 5})
	if err != nil || len(listRes.Items) == 0 {
		t.Fatalf("ListItems: %v", err)
	}
	slot, err := svc.SaveClipItemToPhraseSlot(ctx, listRes.Items[0].ID, grpID, 4, "分支审查")
	if err != nil {
		t.Fatalf("SaveClipItemToPhraseSlot: %v", err)
	}
	if slot.Title != "分支审查" || slot.Content != "请帮我全面审查当前分支的改动" {
		t.Fatalf("unexpected saved slot: %+v", slot)
	}
}
