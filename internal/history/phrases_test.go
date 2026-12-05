package history_test

import (
	"context"
	"errors"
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
	dispatchErr           error
}

func (m *mockDirectTyper) TryTypePhrase(text string, autoSubmit bool) (bool, error) {
	if !platform.CanTypePhraseAsUnicode(text, 128) {
		return false, nil
	}
	m.directTypeCalls++
	m.directTypedText = text
	m.directTypedAutoSubmit = autoSubmit
	return true, m.dispatchErr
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
	if err := svc.PastePhrase(ctx, grpID, 1, false); err != nil || typer.directTypedAutoSubmit || typer.directTypeCalls != 2 {
		t.Fatalf("immediate insert-only err=%v submit=%v calls=%d", err, typer.directTypedAutoSubmit, typer.directTypeCalls)
	}
	typer.dispatchErr = errors.New("partial dispatch")
	if err := svc.PastePhrase(ctx, grpID, 1, true); !errors.Is(err, typer.dispatchErr) || len(baseMock.WriteHistory) != 0 {
		t.Fatalf("partial dispatch retried or lost error: err=%v writes=%d", err, len(baseMock.WriteHistory))
	}
	// An IME can copy committed text even though the sender never wrote the clipboard.
	if err := svc.ClearPhraseSlot(ctx, grpID, 1); err != nil {
		t.Fatal(err)
	}
	if err := svc.Ingest(ctx, capture.IngestPayload{PrimaryType: model.TypeText, PlainText: "\uFEFF继续执行并跑完整单测\r\n"}); err != nil {
		t.Fatal(err)
	}
	items, err := svc.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Limit: 10})
	if err != nil || len(items.Items) != 0 {
		t.Fatalf("recent direct input echo: items=%+v err=%v", items, err)
	}
}

func TestPastePhrase_NeverPollutesHistory_EvenWhenRemoteBridgeStripsMarkers(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	cfgMgr, _ := config.NewFileManager(filepath.Join(tmp, "config.json"))
	blobs, _ := blob.NewFSManager(
		filepath.Join(tmp, "blobs"),
		filepath.Join(tmp, "thumbs"),
		filepath.Join(tmp, "icons"),
	)
	st, err := store.OpenSQLiteStore(filepath.Join(tmp, "clipgear.db"))
	if err != nil {
		t.Fatalf("OpenSQLiteStore: %v", err)
	}
	defer st.Close()

	mockPlat := platform.NewMockPlatform()
	svc := history.NewService(cfgMgr, st, blobs, mockPlat, mockPlat, mockPlat, nil)
	svc.SetPhraseRestoreDelayForTest(40 * time.Millisecond)

	mockPlat.PushSnapshot(platform.RawSnapshot{
		ChangeCount: 100,
		Formats: []platform.FormatData{
			{UTI: "public.utf8-plain-text", Bytes: []byte("original-user-code")},
		},
	})

	groups, _ := svc.ListPhraseGroups(ctx)
	grpID := groups[0].ID
	const phraseText = "PR已合并\r\n  清理分支并完成任务"
	if _, err := svc.UpsertPhraseSlot(ctx, grpID, 1, "合并收尾", phraseText); err != nil {
		t.Fatalf("UpsertPhraseSlot: %v", err)
	}

	if err := svc.PastePhrase(ctx, grpID, 1, true); err != nil {
		t.Fatalf("PastePhrase: %v", err)
	}

	// 验证写入剪贴板时携带了标准 TransientType 与 AutoGeneratedType 标记
	if len(mockPlat.PastedSnapshots) != 1 {
		t.Fatalf("expected 1 pasted snapshot, got %d", len(mockPlat.PastedSnapshots))
	}
	sawTransient := false
	for _, f := range mockPlat.PastedSnapshots[0].Formats {
		if f.UTI == "org.nspasteboard.TransientType" {
			sawTransient = true
		}
	}
	if !sawTransient {
		t.Fatalf("expected org.nspasteboard.TransientType marker on PastePhrase clipboard write, got %+v", mockPlat.PastedSnapshots[0].Formats)
	}

	// 模拟 UU 远程等第三方跨端剪贴板在还原前剥离全部标记并重写剪贴板（推进 ChangeCount），以及对端设备收到裸文本触发 Ingest
	mockPlat.PushSnapshot(platform.RawSnapshot{
		ChangeCount: 105,
		IsSelfWrite: false,
		IsSensitive: false,
		Formats: []platform.FormatData{
			{UTI: "public.utf8-plain-text", Bytes: []byte(phraseText)},
		},
	})
	if err := svc.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeText,
		PlainText:   phraseText,
		SourceApp:   platform.AppInfo{BundleID: "com.netease.uuremote", Name: "UU远程"},
	}); err != nil {
		t.Fatalf("Ingest echoed phrase error = %v", err)
	}

	// 等待还原完成：即便 ChangeCount 被推进到 105，只要内容仍是刚发出的短语，也应正常还原原剪贴板，且还原动作同样不入历史
	svc.Wait()
	restored, _ := mockPlat.ReadCurrent()
	if len(restored.Formats) == 0 || string(restored.Formats[0].Bytes) != "original-user-code" {
		t.Fatalf("expected original clipboard still restored when bridge rewrote same phrase text, got %+v", restored)
	}
	if err := svc.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeText,
		PlainText:   "original-user-code",
		SourceApp:   platform.AppInfo{BundleID: "com.netease.uuremote", Name: "UU远程"},
	}); err != nil {
		t.Fatalf("Ingest echoed restore error = %v", err)
	}

	// 验证另一台独立设备（无本地 relay 缓存，仅同步了相同 phrase_slots）收到 UU 远程同步过去的裸短语文本时同样绝不入库
	tmpB := t.TempDir()
	cfgMgrB, _ := config.NewFileManager(filepath.Join(tmpB, "config.json"))
	blobsB, _ := blob.NewFSManager(filepath.Join(tmpB, "blobs"), filepath.Join(tmpB, "thumbs"), filepath.Join(tmpB, "icons"))
	stB, _ := store.OpenSQLiteStore(filepath.Join(tmpB, "clipgear.db"))
	defer stB.Close()
	mockPlatB := platform.NewMockPlatform()
	svcB := history.NewService(cfgMgrB, stB, blobsB, mockPlatB, mockPlatB, mockPlatB, nil)
	groupsB, _ := svcB.ListPhraseGroups(ctx)
	_, _ = svcB.UpsertPhraseSlot(ctx, groupsB[0].ID, 1, "合并收尾", phraseText)
	if err := svcB.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeRichText,
		PlainText:   "\uFEFFPR已合并\r  清理分支并完成任务\r\n",
	}); err != nil {
		t.Fatalf("svcB Ingest echoed phrase error = %v", err)
	}

	listA, _ := svc.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Limit: 10})
	listB, _ := svcB.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Limit: 10})
	if len(listA.Items) != 0 || len(listB.Items) != 0 {
		t.Fatalf("expected 0 items in clipboard history on both devices, got A=%+v B=%+v", listA.Items, listB.Items)
	}
	// Real edits (including indentation changes) still enter history.
	if err := svcB.Ingest(ctx, capture.IngestPayload{PrimaryType: model.TypeText, PlainText: "PR已合并\n清理分支并完成任务"}); err != nil {
		t.Fatal(err)
	}

	// 清空该快捷短语槽位后，普通复制该文本应恢复正常入库
	if err := svcB.ClearPhraseSlot(ctx, groupsB[0].ID, 1); err != nil {
		t.Fatalf("ClearPhraseSlot: %v", err)
	}
	if err := svcB.Ingest(ctx, capture.IngestPayload{
		PrimaryType: model.TypeText,
		PlainText:   phraseText,
	}); err != nil {
		t.Fatalf("svcB Ingest after ClearPhraseSlot: %v", err)
	}
	listBAfterClear, _ := svcB.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Limit: 10})
	if len(listBAfterClear.Items) != 2 {
		t.Fatalf("expected normal copy ingested once phrase slot is cleared, got %+v", listBAfterClear.Items)
	}
}

func TestPastePhrase_DefaultRestoreDelayProtectsSlowAsyncPaste_AndInheritsAcrossBridgeRewrites(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	cfgMgr, _ := config.NewFileManager(filepath.Join(tmp, "config.json"))
	blobs, _ := blob.NewFSManager(
		filepath.Join(tmp, "blobs"),
		filepath.Join(tmp, "thumbs"),
		filepath.Join(tmp, "icons"),
	)
	st, err := store.OpenSQLiteStore(filepath.Join(tmp, "clipgear.db"))
	if err != nil {
		t.Fatalf("OpenSQLiteStore: %v", err)
	}
	defer st.Close()

	mockPlat := platform.NewMockPlatform()
	// 使用真实生产默认还原延迟（不调用 SetPhraseRestoreDelayForTest 缩短），验证 Electron 慢速异步读取 ⌘V 绝不会读到旧剪贴板内容
	svc := history.NewService(cfgMgr, st, blobs, mockPlat, mockPlat, mockPlat, nil)

	pngStub := []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0x01, 0x02}
	mockPlat.PushSnapshot(platform.RawSnapshot{
		ChangeCount: 200,
		Formats: []platform.FormatData{
			{UTI: "public.png", Bytes: pngStub},
		},
	})

	groups, _ := svc.ListPhraseGroups(ctx)
	grpID := groups[0].ID
	const slot1Text = "第一行说明\n第二行指令"
	const slot2Text = "请继续完善边界单测"
	_, _ = svc.UpsertPhraseSlot(ctx, grpID, 1, "多行指令", slot1Text)
	_, _ = svc.UpsertPhraseSlot(ctx, grpID, 2, "补充单测", slot2Text)

	if err := svc.PastePhrase(ctx, grpID, 1, true); err != nil {
		t.Fatalf("PastePhrase(slot 1): %v", err)
	}

	// 模拟 Electron / Antigravity 在 CGEventPost 返回 350ms 后才完成跨进程异步读取系统剪贴板（v0.5.5 的 220ms 在此处会提前还原回旧图片！）
	time.Sleep(350 * time.Millisecond)
	asyncTargetRead, err := mockPlat.ReadCurrent()
	if err != nil || len(asyncTargetRead.Formats) == 0 || string(asyncTargetRead.Formats[0].Bytes) != slot1Text {
		t.Fatalf("expected clipboard at +350ms to still hold phrase %q (never prematurely restored old PNG), got %+v", slot1Text, asyncTargetRead)
	}

	// 模拟在还原计时器到期前，UU 远程 / 豆包输入法剥离标记并以 CRLF 重写了第 1 条短语（推进 ChangeCount），随后用户紧接着发送第 2 条短语
	mockPlat.PushSnapshot(platform.RawSnapshot{
		ChangeCount: 208,
		IsSelfWrite: false,
		IsSensitive: false,
		Formats: []platform.FormatData{
			{UTI: "public.utf8-plain-text", Bytes: []byte("第一行说明\r\n第二行指令")},
		},
	})
	svc.SetPhraseRestoreDelayForTest(40 * time.Millisecond)
	if err := svc.PastePhrase(ctx, grpID, 2, true); err != nil {
		t.Fatalf("PastePhrase(slot 2 after bridge rewrite): %v", err)
	}

	svc.Wait()
	finalSnap, _ := mockPlat.ReadCurrent()
	if len(finalSnap.Formats) != 1 || finalSnap.Formats[0].UTI != "public.png" {
		t.Fatalf("expected original PNG clipboard inherited and restored after consecutive phrase sends with bridge rewrite, got %+v", finalSnap)
	}
}

type copyDuringRestore struct{ *platform.MockPlatform }

func (c copyDuringRestore) WriteFormatsIfUnchanged(seq int64, formats []platform.FormatData, files []string, self bool) (int64, error) {
	if len(formats) > 0 && string(formats[0].Bytes) == "original" {
		c.PushSnapshot(platform.RawSnapshot{ChangeCount: seq + 1, Formats: []platform.FormatData{
			{UTI: "public.utf8-plain-text", Bytes: []byte("new user copy")},
		}})
	}
	return c.MockPlatform.WriteFormatsIfUnchanged(seq, formats, files, self)
}

func TestPastePhrase_RespectsCopyBetweenRestoreCheckAndWrite(t *testing.T) {
	ctx := context.Background()
	st, err := store.OpenSQLiteStore(filepath.Join(t.TempDir(), "clips.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	clip := copyDuringRestore{platform.NewMockPlatform()}
	svc := history.NewService(nil, st, nil, clip, clip, clip, nil)
	svc.SetPhraseRestoreDelayForTest(time.Millisecond)
	if _, err := svc.ListPhraseGroups(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.UpsertPhraseSlot(ctx, model.DefaultPhraseGroupID, 1, "", "first\nsecond"); err != nil {
		t.Fatal(err)
	}
	clip.PushSnapshot(platform.RawSnapshot{ChangeCount: 10, Formats: []platform.FormatData{
		{UTI: "public.utf8-plain-text", Bytes: []byte("original")},
	}})
	if err := svc.PastePhrase(ctx, model.DefaultPhraseGroupID, 1, true); err != nil {
		t.Fatal(err)
	}
	svc.Wait()
	current, err := clip.ReadCurrent()
	if err != nil || len(current.Formats) != 1 || string(current.Formats[0].Bytes) != "new user copy" {
		t.Fatalf("clipboard after concurrent copy = %+v, err = %v", current, err)
	}
	clip.PushSnapshot(platform.RawSnapshot{IsEmpty: true, ChangeCount: 20})
	if err := svc.PastePhrase(ctx, model.DefaultPhraseGroupID, 1, false); err != nil {
		t.Fatal(err)
	}
	svc.Wait()
	if current, err := clip.ReadCurrent(); err != nil || !current.IsEmpty {
		t.Fatalf("expected original empty clipboard, got %+v, err = %v", current, err)
	}
}
