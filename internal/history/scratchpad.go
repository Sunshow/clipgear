package history

import (
	"context"
	"errors"
	"time"

	"clipgear/internal/capture"
	"clipgear/internal/platform"
	"clipgear/pkg/model"
)

func (s *DefaultService) emitScratchpadChanged(reason string) {
	if s.events != nil {
		s.events.Emit("scratchpad:changed", map[string]any{
			"reason": reason,
		})
	}
}

func (s *DefaultService) ListScratchNotes(ctx context.Context) ([]model.ScratchNote, error) {
	return s.store.ListScratchNotes(ctx)
}

func (s *DefaultService) CreateScratchNote(ctx context.Context, title, content string) (*model.ScratchNote, error) {
	id, err := model.NewID()
	if err != nil {
		return nil, err
	}
	note, err := s.store.CreateScratchNote(ctx, id, title, content, time.Now().UnixMilli())
	if err != nil {
		return nil, err
	}
	s.emitScratchpadChanged("note_created")
	return note, nil
}

func (s *DefaultService) UpdateScratchNote(ctx context.Context, id, title, content string) (*model.ScratchNote, error) {
	prevNotes, _ := s.store.ListScratchNotes(ctx)
	var prevUpdated int64
	for _, n := range prevNotes {
		if n.ID == id {
			prevUpdated = n.UpdatedAt
			break
		}
	}
	note, err := s.store.UpdateScratchNote(ctx, id, title, content, time.Now().UnixMilli())
	if err != nil {
		return nil, err
	}
	if note != nil && note.UpdatedAt != prevUpdated {
		s.emitScratchpadChanged("note_updated")
	}
	return note, nil
}

func (s *DefaultService) ReorderScratchNotes(ctx context.Context, orderedIDs []string) error {
	if err := s.store.ReorderScratchNotes(ctx, orderedIDs, time.Now().UnixMilli()); err != nil {
		return err
	}
	s.emitScratchpadChanged("notes_reordered")
	return nil
}

func (s *DefaultService) DeleteScratchNote(ctx context.Context, id string) error {
	if err := s.store.DeleteScratchNote(ctx, id, time.Now().UnixMilli()); err != nil {
		return err
	}
	s.emitScratchpadChanged("note_deleted")
	return nil
}

// CopyScratchText 将随手记中的文本写入系统剪贴板（标记为自写，不重复刷入剪贴板历史；用户也可按需显式复制）。
// 注意：直接调用原生系统剪贴板比 WebView navigator.clipboard 在无焦点面板或跨平台下更可靠，且自带不污染剪贴板流水账特性！
func (s *DefaultService) CopyScratchText(_ context.Context, text string) error {
	if text == "" {
		return errors.New("复制内容为空")
	}
	if s.clipboard == nil {
		return errors.New("clipboard provider unavailable")
	}
	if suppressor, ok := s.store.(interface {
		RecordClipboardEcho(keys []string, ttl time.Duration)
	}); ok {
		hash := model.HashText(text)
		suppressor.RecordClipboardEcho([]string{"transient:" + hash}, 5*time.Second)
	}
	_ = capture.ClassifyTextValue
	return s.clipboard.WriteFormats([]platform.FormatData{
		{UTI: "public.utf8-plain-text", Bytes: []byte(text)},
	}, nil, true)
}
