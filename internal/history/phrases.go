package history

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"clipgear/internal/platform"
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

	// 1. 暂存写入前的系统剪贴板快照（仅对非敏感且非空内容启用自动还原）
	var (
		restoreFormats []platform.FormatData
		restoreFiles   []string
		canRestore     bool
	)
	if prevSnap, rErr := s.clipboard.ReadCurrent(); rErr == nil && prevSnap != nil && !prevSnap.IsSensitive {
		if len(prevSnap.Formats) > 0 || len(prevSnap.FileURLs) > 0 {
			restoreFormats = cloneFormatsForRestore(prevSnap.Formats)
			restoreFiles = slices.Clone(prevSnap.FileURLs)
			canRestore = true
		}
	}

	// 2. 携带 markSelfWrite=true 写入短语纯文本，绝不污染剪贴板历史
	if err := s.clipboard.WriteFormats([]platform.FormatData{
		{UTI: "public.utf8-plain-text", Bytes: []byte(targetText)},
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

	// 3. 恢复原窗口焦点并触发粘贴（及可选自动回车提交）
	trusted := s.win.IsAccessibilityTrusted(false)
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

	// 4. 仅在辅助功能已开启（已完成自动粘贴）且有前序内容时，延迟校验 ChangeCount 未变化后静默恢复原系统剪贴板
	if trusted && canRestore && afterWriteSeq >= 0 && s.phraseRestoreDelay > 0 {
		delay := s.phraseRestoreDelay
		s.bgWg.Add(1)
		go func() {
			defer s.bgWg.Done()
			time.Sleep(delay)
			curSnap, cErr := s.clipboard.ReadCurrent()
			if cErr != nil || curSnap == nil || curSnap.ChangeCount != afterWriteSeq {
				return
			}
			_ = s.clipboard.WriteFormats(restoreFormats, restoreFiles, true)
		}()
	}

	return nil
}
