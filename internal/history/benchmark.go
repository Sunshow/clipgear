package history

import (
	"context"
	"fmt"
	"slices"
	"time"
	"unicode/utf8"

	"clipgear/internal/store"
	"clipgear/pkg/model"
)

func computeP95(samples []int64) int64 {
	if len(samples) == 0 {
		return 0
	}
	sorted := slices.Clone(samples)
	slices.Sort(sorted)
	idx := int(float64(len(sorted)-1) * 0.95)
	return sorted[idx]
}

func (s *DefaultService) RunBenchmark(ctx context.Context, count int) (*model.BenchmarkReport, error) {
	if count <= 0 {
		count = 50000
	}
	_, _ = s.store.DeleteBenchmarkItems(ctx)
	cfg := s.cfgMgr.Get()
	baseNow := time.Now().UnixMilli() - int64(count)*10
	records := make([]store.UpsertRecord, 0, count)

	for i := 0; i < count; i++ {
		id, err := model.NewID()
		if err != nil {
			return nil, err
		}
		var pType model.PrimaryType
		var text string
		var meta string

		switch i % 5 {
		case 0:
			pType = model.TypeText
			text = fmt.Sprintf("【Seller-Node%d】Listing 定时同步超时 scheduleId: %d trace=bench-%d", i%16, 5491300000+i, i)
			meta = "{}"
		case 1:
			pType = model.TypeText
			text = fmt.Sprintf("SafeJacksonAutoMappingRequestParameterResolver_%d_Handler", i)
			meta = "{}"
		case 2:
			pType = model.TypeLink
			text = fmt.Sprintf("https://github.com/Sunshow/clipgear/issues/%d", i+1)
			meta = `{"host":"github.com","scheme":"https"}`
		case 3:
			pType = model.TypeColor
			text = fmt.Sprintf("#%06X", (i*2654435761)&0xFFFFFF)
			meta = fmt.Sprintf(`{"hex":"%s","raw":"%s"}`, text, text)
		default:
			pType = model.TypeText
			text = fmt.Sprintf("/etc/nginx/ssl/rustfs-%d.wududu.com/fullchain.pem", i)
			meta = "{}"
		}

		records = append(records, store.UpsertRecord{
			ID:            id,
			ContentHash:   model.HashText(text),
			PrimaryType:   pType,
			PlainText:     text,
			CharCount:     utf8.RuneCountInString(text),
			ByteSize:      int64(len(text)),
			PreviewMeta:   meta,
			SourceAppID:   model.BenchmarkAppBundleID,
			SourceAppName: "ClipGear Benchmark",
			DeviceID:      cfg.DeviceID,
			NowMs:         baseNow + int64(i)*10,
			Formats: []store.FormatRecord{
				{UTIType: "public.utf8-plain-text", ByteSize: int64(len(text)), InlineData: []byte(text)},
			},
		})
	}

	if err := s.store.BulkInsertBenchmarkItems(ctx, records); err != nil {
		return nil, err
	}

	trigramQueries := []string{"同步超时", "AutoMapping", "wududu.com", "scheduleId", "clipgear/issues"}
	shortQueries := []string{"定时", "10", "Go", "ZZ"}
	var trigramTimes, shortTimes, pageTimes []int64

	for i := 0; i < 15; i++ {
		t0 := time.Now()
		_, _ = s.ListItems(ctx, model.ListQuery{
			Filter:       model.FilterAll,
			Keyword:      trigramQueries[i%len(trigramQueries)],
			Limit:        50,
			IncludeTotal: i == 0,
		})
		trigramTimes = append(trigramTimes, time.Since(t0).Milliseconds())

		t1 := time.Now()
		_, _ = s.ListItems(ctx, model.ListQuery{
			Filter:       model.FilterAll,
			Keyword:      shortQueries[i%len(shortQueries)],
			Limit:        50,
			IncludeTotal: true,
		})
		shortTimes = append(shortTimes, time.Since(t1).Milliseconds())

		t2 := time.Now()
		_, _ = s.ListItems(ctx, model.ListQuery{Filter: model.FilterAll, Limit: 50})
		pageTimes = append(pageTimes, time.Since(t2).Milliseconds())
	}

	s.emitChanged("ingested", "")
	return &model.BenchmarkReport{
		GeneratedCount:     count,
		TrigramSearchP95Ms: computeP95(trigramTimes),
		ShortSearchP95Ms:   computeP95(shortTimes),
		FirstPageP95Ms:     computeP95(pageTimes),
	}, nil
}

func (s *DefaultService) ClearBenchmarkData(ctx context.Context) (int64, error) {
	deleted, err := s.store.DeleteBenchmarkItems(ctx)
	if err != nil {
		return 0, err
	}
	// 仅统计当前存活引用并回收孤儿 Blob，绝不触发用户的按天数/条数淘汰策略
	func() {
		s.blobMu.Lock()
		defer s.blobMu.Unlock()
		if refs, refErr := s.store.RunRetentionAndPurge(ctx, 0, 0, 0, time.Now().UnixMilli()); refErr == nil {
			_, _ = s.blobs.DeleteUnreferenced(refs)
		}
	}()
	_ = s.store.Vacuum(ctx)
	s.emitChanged("deleted", "")
	return deleted, nil
}
