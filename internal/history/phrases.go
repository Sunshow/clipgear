package history

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"slices"
	"strings"
	"time"

	"clipgear/internal/platform"
	"clipgear/internal/store"
	"clipgear/pkg/model"
)

func (s *DefaultService) SetPhraseRestoreDelayForTest(d time.Duration) {
	s.phraseRestoreDelay = d
}

func (s *DefaultService) emitPhrasesChanged(reason string) {
	if s.events != nil {
		s.events.Emit("phrases:changed", map[string]any{
			"reason": reason,
		})
	}
}

func (s *DefaultService) ListPhraseGroups(ctx context.Context) ([]model.PhraseGroup, error) {
	return s.store.ListPhraseGroups(ctx)
}

func (s *DefaultService) CreatePhraseGroup(ctx context.Context, name string) (*model.PhraseGroup, error) {
	id, err := model.NewID()
	if err != nil {
		return nil, err
	}
	grp, err := s.store.CreatePhraseGroup(ctx, id, name, time.Now().UnixMilli())
	if err != nil {
		return nil, err
	}
	s.emitPhrasesChanged("group_created")
	return grp, nil
}

func (s *DefaultService) RenamePhraseGroup(ctx context.Context, id, name string) error {
	if err := s.store.RenamePhraseGroup(ctx, id, name, time.Now().UnixMilli()); err != nil {
		return err
	}
	s.emitPhrasesChanged("group_renamed")
	return nil
}

func (s *DefaultService) ReorderPhraseGroups(ctx context.Context, orderedIDs []string) error {
	if err := s.store.ReorderPhraseGroups(ctx, orderedIDs, time.Now().UnixMilli()); err != nil {
		return err
	}
	s.emitPhrasesChanged("groups_reordered")
	return nil
}

func (s *DefaultService) DeletePhraseGroup(ctx context.Context, id string) error {
	if err := s.store.DeletePhraseGroup(ctx, id, time.Now().UnixMilli()); err != nil {
		return err
	}
	s.emitPhrasesChanged("group_deleted")
	return nil
}

func (s *DefaultService) UpsertPhraseSlot(ctx context.Context, groupID string, slotNum int, title, content string) (*model.PhraseSlot, error) {
	slot, err := s.store.UpsertPhraseSlot(ctx, groupID, slotNum, title, content, time.Now().UnixMilli())
	if err != nil {
		return nil, err
	}
	s.emitPhrasesChanged("slot_updated")
	return slot, nil
}

func (s *DefaultService) ClearPhraseSlot(ctx context.Context, groupID string, slotNum int) error {
	if err := s.store.ClearPhraseSlot(ctx, groupID, slotNum, time.Now().UnixMilli()); err != nil {
		return err
	}
	s.emitPhrasesChanged("slot_cleared")
	return nil
}

func (s *DefaultService) SwapPhraseSlots(ctx context.Context, groupID string, slotA, slotB int) error {
	if err := s.store.SwapPhraseSlots(ctx, groupID, slotA, slotB, time.Now().UnixMilli()); err != nil {
		return err
	}
	s.emitPhrasesChanged("slots_swapped")
	return nil
}

func (s *DefaultService) SaveClipItemToPhraseSlot(ctx context.Context, itemID string, groupID string, slotNum int, title string) (*model.PhraseSlot, error) {
	detail, _, err := s.store.GetItemByID(ctx, itemID)
	if err != nil {
		return nil, err
	}
	text := detail.PlainText
	if strings.TrimSpace(text) == "" {
		return nil, errors.New("当前记录没有可存入快捷短语的文本内容")
	}
	return s.UpsertPhraseSlot(ctx, groupID, slotNum, title, text)
}

func cloneFormatsForRestore(in []platform.FormatData) []platform.FormatData {
	out := make([]platform.FormatData, len(in))
	for i, f := range in {
		out[i] = platform.FormatData{
			UTI:   f.UTI,
			Bytes: slices.Clone(f.Bytes),
		}
	}
	return out
}

func snapshotPlainTextEquals(snap *platform.RawSnapshot, target string) bool {
	if snap == nil || len(snap.FileURLs) > 0 {
		return false
	}
	normTarget := strings.ReplaceAll(target, "\r\n", "\n")
	for _, f := range snap.Formats {
		switch f.UTI {
		case "public.png", "public.tiff":
			if len(f.Bytes) > 0 {
				return false
			}
		case "public.utf8-plain-text":
			return strings.ReplaceAll(string(f.Bytes), "\r\n", "\n") == normTarget
		}
	}
	return false
}

func buildRestoreEchoKeys(fmts []platform.FormatData, files []string) []string {
	var keys []string
	if len(files) > 0 {
		norm := model.NormalizeFilePaths(files)
		if len(norm) > 0 {
			fh := model.HashFiles(norm)
			keys = append(keys, "relay:"+fh, "transient:"+fh)
			for _, fp := range norm {
				if st, err := os.Stat(fp); err == nil && st.Mode().IsRegular() && st.Size() > 0 && st.Size() <= 16*1024*1024 {
					if data, rErr := os.ReadFile(fp); rErr == nil {
						sum := sha256.Sum256(data)
						shaHex := hex.EncodeToString(sum[:])
						keys = append(keys, "relay:file-sha256:"+shaHex, "transient:file-sha256:"+shaHex)
					}
				}
			}
		}
		return keys
	}
	var plainText string
	var hasPlain bool
	var imgBytes []byte
	for _, f := range fmts {
		switch f.UTI {
		case "public.utf8-plain-text":
			plainText = string(f.Bytes)
			hasPlain = true
		case "public.png":
			if len(f.Bytes) > 0 {
				imgBytes = f.Bytes
			}
		case "public.tiff":
			if len(imgBytes) == 0 && len(f.Bytes) > 0 {
				imgBytes = f.Bytes
			}
		}
	}
	if len(imgBytes) > 0 && (!hasPlain || strings.TrimSpace(plainText) == "") {
		ih := model.HashImage(imgBytes)
		sum := sha256.Sum256(imgBytes)
		bh := hex.EncodeToString(sum[:])
		keys = append(keys, "relay:"+ih, "transient:"+ih, "relay:blob:"+bh, "transient:blob:"+bh)
	} else if hasPlain && strings.TrimSpace(plainText) != "" {
		th := model.HashText(plainText)
		keys = append(keys, "relay:"+th, "transient:"+th)
	}
	return keys
}

func (s *DefaultService) PastePhrase(ctx context.Context, groupID string, slotNum int, autoSubmit bool) error {
	if slotNum < 1 || slotNum > model.PhraseSlotCount {
		return errors.New("快捷短语槽位必须在 1~10 之间")
	}
	groups, err := s.store.ListPhraseGroups(ctx)
	if err != nil {
		return err
	}
	var targetText string
	found := false
	for _, g := range groups {
		if g.ID != groupID {
			continue
		}
		if slotNum-1 < len(g.Slots) {
			targetText = g.Slots[slotNum-1].Content
			found = true
		}
		break
	}
	if !found || strings.TrimSpace(targetText) == "" {
		return errors.New("当前槽位为空，无法发送")
	}

	s.phraseSendMu.Lock()
	defer s.phraseSendMu.Unlock()

	trusted := s.win.IsAccessibilityTrusted(false)
	// Windows 单行纯文本快速通道：通过单次 SendInput(KEYEVENTF_UNICODE + VK_RETURN) 原子注入内核队列，0ms 等待且完全不触碰系统剪贴板
	if trusted {
		if typer, ok := s.win.(platform.DirectPhraseTyper); ok && typer.CanDirectTypePhrase(targetText) {
			if typeErr := typer.RestoreFocusAndTypePhrase(targetText, autoSubmit); typeErr != nil {
				if s.events != nil {
					s.events.Emit("app:toast", map[string]any{"level": "error", "message": "发送快捷短语失败: " + typeErr.Error()})
				}
				return typeErr
			}
			return nil
		}
	}

	// 1. 暂存写入前的系统剪贴板快照（若上一次短语尚未到达还原时间点且无外部新复制，则继承最初的用户剪贴板内容如图片/代码）
	s.phraseRestoreMu.Lock()
	s.phraseRestoreGen++
	myGen := s.phraseRestoreGen
	var (
		restoreFormats []platform.FormatData
		restoreFiles   []string
		canRestore     bool
	)
	if prevSnap, rErr := s.clipboard.ReadCurrent(); rErr == nil && prevSnap != nil {
		if s.hasPendingOrig && s.pendingPhraseSeq >= 0 &&
			(prevSnap.ChangeCount == s.pendingPhraseSeq || (s.pendingPhraseText != "" && snapshotPlainTextEquals(prevSnap, s.pendingPhraseText))) {
			restoreFormats = cloneFormatsForRestore(s.pendingOrigFormats)
			restoreFiles = slices.Clone(s.pendingOrigFiles)
			canRestore = true
		} else if !prevSnap.IsSensitive && (len(prevSnap.Formats) > 0 || len(prevSnap.FileURLs) > 0) {
			restoreFormats = cloneFormatsForRestore(prevSnap.Formats)
			restoreFiles = slices.Clone(prevSnap.FileURLs)
			canRestore = true
		} else {
			s.hasPendingOrig = false
			s.pendingOrigFormats = nil
			s.pendingOrigFiles = nil
			s.pendingPhraseSeq = -1
			s.pendingPhraseText = ""
		}
	}
	s.phraseRestoreMu.Unlock()

	// 2. 登记回环抑制指纹，并同时携带 markSelfWrite=true 与标准瞬态剪贴板标记写入短语纯文本，绝不污染剪贴板历史
	phraseHash := model.HashText(targetText)
	if echoSup, ok := s.store.(store.ClipboardEchoSuppressor); ok {
		echoSup.RecordClipboardEcho([]string{"relay:" + phraseHash, "transient:" + phraseHash}, 25*time.Second)
	}
	if err := s.clipboard.WriteFormats([]platform.FormatData{
		{UTI: "public.utf8-plain-text", Bytes: []byte(targetText)},
		{UTI: "org.nspasteboard.TransientType", Bytes: []byte("1")},
		{UTI: "org.nspasteboard.AutoGeneratedType", Bytes: []byte("1")},
	}, nil, true); err != nil {
		if s.events != nil {
			s.events.Emit("app:toast", map[string]any{"level": "error", "message": "写入系统剪贴板失败: " + err.Error()})
		}
		return err
	}

	var afterWriteSeq int64 = -1
	if afterSnap, aErr := s.clipboard.ReadCurrent(); aErr == nil && afterSnap != nil {
		afterWriteSeq = afterSnap.ChangeCount
	}

	s.phraseRestoreMu.Lock()
	if canRestore && afterWriteSeq >= 0 {
		s.hasPendingOrig = true
		s.pendingOrigFormats = cloneFormatsForRestore(restoreFormats)
		s.pendingOrigFiles = slices.Clone(restoreFiles)
		s.pendingPhraseSeq = afterWriteSeq
		s.pendingPhraseText = targetText
	} else {
		s.hasPendingOrig = false
		s.pendingOrigFormats = nil
		s.pendingOrigFiles = nil
		s.pendingPhraseSeq = -1
		s.pendingPhraseText = ""
	}
	s.phraseRestoreMu.Unlock()

	// 3. 同步等待恢复原窗口焦点并完成 ⌘V（及可选自动回车提交）投递
	var pasteErr error
	if submitter, ok := s.win.(platform.PasteSubmitter); ok {
		pasteErr = submitter.RestoreFocusAndPasteWithOptions(trusted, autoSubmit)
	} else {
		pasteErr = s.win.RestoreFocusAndPaste(trusted)
	}
	if pasteErr != nil {
		if s.events != nil {
			s.events.Emit("app:toast", map[string]any{"level": "error", "message": "恢复焦点或自动粘贴失败: " + pasteErr.Error()})
		}
		return pasteErr
	}

	// 4. 在 ⌘V / Return 已投递完毕之后再开始延迟计时，校验代数与 ChangeCount 未变化后静默恢复原系统剪贴板
	if trusted && canRestore && afterWriteSeq >= 0 && s.phraseRestoreDelay > 0 {
		delay := s.phraseRestoreDelay
		s.bgWg.Add(1)
		go func(gen uint64, expectedSeq int64, fmts []platform.FormatData, files []string) {
			defer s.bgWg.Done()
			time.Sleep(delay)

			s.phraseRestoreMu.Lock()
			if s.phraseRestoreGen != gen {
				s.phraseRestoreMu.Unlock()
				return
			}
			curSnap, cErr := s.clipboard.ReadCurrent()
			if cErr != nil || curSnap == nil || (curSnap.ChangeCount != expectedSeq && !snapshotPlainTextEquals(curSnap, targetText)) {
				s.hasPendingOrig = false
				s.pendingOrigFormats = nil
				s.pendingOrigFiles = nil
				s.pendingPhraseSeq = -1
				s.pendingPhraseText = ""
				s.phraseRestoreMu.Unlock()
				return
			}
			if echoSup, ok := s.store.(store.ClipboardEchoSuppressor); ok {
				if restoreKeys := buildRestoreEchoKeys(fmts, files); len(restoreKeys) > 0 {
					echoSup.RecordClipboardEcho(restoreKeys, 25*time.Second)
				}
			}
			_ = s.clipboard.WriteFormats(fmts, files, true)
			s.hasPendingOrig = false
			s.pendingOrigFormats = nil
			s.pendingOrigFiles = nil
			s.pendingPhraseSeq = -1
			s.pendingPhraseText = ""
			s.phraseRestoreMu.Unlock()
		}(myGen, afterWriteSeq, restoreFormats, restoreFiles)
	}

	return nil
}
