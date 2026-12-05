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

	// 4. 模拟系统剪贴板原本存有一张图片 + 慢速窗口激活粘贴（耗时大于还原延迟）：
	//    验证粘贴时刻绝不会被抢先覆盖回图片，且连续快速发送 1 号位、2 号位均准确发出对应短语，最终仍能还原原图片
	if _, err := svc.UpsertPhraseSlot(ctx, grpID, 2, "先出方案", "请先输出实施方案，不要直接改代码"); err != nil {
		t.Fatalf("UpsertPhraseSlot(2): %v", err)
	}
	pngStub := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}
	mockPlat.PushSnapshot(platform.RawSnapshot{
		ChangeCount: 1500,
		Formats: []platform.FormatData{
			{UTI: "public.png", Bytes: pngStub},
		},
	})
	mockPlat.PastedSnapshots = nil
	mockPlat.SimulatedPasteDelay = 45 * time.Millisecond
	svc.SetPhraseRestoreDelayForTest(25 * time.Millisecond)

	if err := svc.PastePhrase(ctx, grpID, 1, true); err != nil {
		t.Fatalf("PastePhrase(slot 1 over image): %v", err)
	}
	// 在 25ms 还原计时器尚未到期前立即发送 2 号位短语
	if err := svc.PastePhrase(ctx, grpID, 2, true); err != nil {
		t.Fatalf("PastePhrase(slot 2 back-to-back): %v", err)
	}
	svc.Wait()
	mockPlat.SimulatedPasteDelay = 0

	if len(mockPlat.PastedSnapshots) != 2 {
		t.Fatalf("expected 2 pasted snapshots, got %d", len(mockPlat.PastedSnapshots))
	}
	if got1 := string(mockPlat.PastedSnapshots[0].Formats[0].Bytes); got1 != "继续并跑单测" {
		t.Fatalf("slot 1 pasted %q, want 继续并跑单测", got1)
	}
	if got2 := string(mockPlat.PastedSnapshots[1].Formats[0].Bytes); got2 != "请先输出实施方案，不要直接改代码" {
		t.Fatalf("slot 2 pasted %q, want 请先输出实施方案，不要直接改代码", got2)
	}
	finalImgSnap, _ := mockPlat.ReadCurrent()
	if len(finalImgSnap.Formats) != 1 || finalImgSnap.Formats[0].UTI != "public.png" {
		t.Fatalf("expected original PNG image restored after back-to-back phrase sends, got %+v", finalImgSnap)
	}

	// 5. 从剪贴板历史一键存入快捷短语槽位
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

type mockDirectTyper struct {
	*platform.MockPlatform
	directTypedText       string
	directTypedAutoSubmit bool
	directTypeCalls       int
}

func (m *mockDirectTyper) CanDirectTypePhrase(text string) bool {
	return len(text) > 0 && text[0] != '\n'
}

func (m *mockDirectTyper) RestoreFocusAndTypePhrase(text string, autoSubmit bool) error {
	m.directTypeCalls++
	m.directTypedText = text
	m.directTypedAutoSubmit = autoSubmit
	return nil
}

func TestPastePhrase_DirectUnicodeTyperFastPath_SkipsClipboardCompletely(t *testing.T) {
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

	baseMock := platform.NewMockPlatform()
	typer := &mockDirectTyper{MockPlatform: baseMock}
	svc := history.NewService(cfgMgr, st, blobs, typer, typer, typer, nil)

	groups, err := svc.ListPhraseGroups(ctx)
	if err != nil || len(groups) == 0 {
		t.Fatalf("ListPhraseGroups: %v", err)
	}
	grpID := groups[0].ID
	if _, err := svc.UpsertPhraseSlot(ctx, grpID, 1, "直接敲入", "继续执行并跑完整单测"); err != nil {
		t.Fatalf("UpsertPhraseSlot: %v", err)
	}

	if err := svc.PastePhrase(ctx, grpID, 1, true); err != nil {
		t.Fatalf("PastePhrase(direct typer): %v", err)
	}
	if typer.directTypeCalls != 1 || typer.directTypedText != "继续执行并跑完整单测" || !typer.directTypedAutoSubmit {
		t.Fatalf("expected direct typer called once with autoSubmit=true, got calls=%d text=%q submit=%v",
			typer.directTypeCalls, typer.directTypedText, typer.directTypedAutoSubmit)
	}
	if len(baseMock.WriteHistory) != 0 || baseMock.PasteCalls != 0 {
		t.Fatalf("expected zero clipboard writes and zero Cmd+V fallback calls on direct typer fast path, got writes=%d pastes=%d",
			len(baseMock.WriteHistory), baseMock.PasteCalls)
	}
}
