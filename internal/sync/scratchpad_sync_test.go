package sync_test

import (
	"context"
	"testing"

	"clipgear/pkg/model"
)

func TestSyncE2E_ScratchNotes_CreateUpdateReorderDeleteAndSeedIsolation(t *testing.T) {
	ctx := context.Background()
	srv := newSyncTestServer(t)
	devA := setupDesktopTestClient(t, "Mac", "dev-mac", false)
	devB := setupDesktopTestClient(t, "Win", "dev-win", false)

	// 设备 B 在登录前先读取过本地默认空白随手记种子（updated_at = 1），验证登录后绝不会覆盖设备 A 的正式内容
	initialB, err := devB.hist.ListScratchNotes(ctx)
	if err != nil || len(initialB) != 1 || initialB[0].ID != model.DefaultScratchNoteID || initialB[0].Content != "" {
		t.Fatalf("unexpected initial B scratch notes: %+v err=%v", initialB, err)
	}

	// 设备 A 在本地编辑默认便签并新建第二页便签，随后注册并开启 E2EE 同步
	initialA, err := devA.hist.ListScratchNotes(ctx)
	if err != nil || len(initialA) != 1 {
		t.Fatalf("unexpected initial A scratch notes: %+v err=%v", initialA, err)
	}
	if _, err := devA.hist.UpdateScratchNote(ctx, initialA[0].ID, "今日待办", "1. 切换开发者签名\n2. 验证自动公证"); err != nil {
		t.Fatalf("UpdateScratchNote(A default) error = %v", err)
	}
	note2, err := devA.hist.CreateScratchNote(ctx, "临时配置", "SERVER_PORT=8090")
	if err != nil {
		t.Fatalf("CreateScratchNote(A note2) error = %v", err)
	}

	auth := model.SyncAuthInput{
		ServerURL:  srv.httpSrv.URL,
		Username:   "scratch-user",
		Password:   "password-12345",
		DeviceName: "Mac",
	}
	if _, err := devA.engine.Register(ctx, auth); err != nil {
		t.Fatalf("Register(A) error = %v", err)
	}
	if _, err := devA.engine.InitVault(ctx, "scratch-vault-pass"); err != nil {
		t.Fatalf("InitVault(A) error = %v", err)
	}
	if _, err := devA.engine.TriggerSyncNow(ctx); err != nil {
		t.Fatalf("TriggerSyncNow(A) error = %v", err)
	}

	auth.DeviceName = "Win"
	if _, err := devB.engine.Login(ctx, auth); err != nil {
		t.Fatalf("Login(B) error = %v", err)
	}
	if _, err := devB.engine.UnlockVault(ctx, "scratch-vault-pass"); err != nil {
		t.Fatalf("UnlockVault(B) error = %v", err)
	}
	if _, err := devB.engine.TriggerSyncNow(ctx); err != nil {
		t.Fatalf("TriggerSyncNow(B) error = %v", err)
	}

	notesB, err := devB.hist.ListScratchNotes(ctx)
	if err != nil || len(notesB) != 2 {
		t.Fatalf("expected 2 synced scratch notes on B, got %+v err=%v", notesB, err)
	}
	if notesB[0].Title != "今日待办" || notesB[0].Content != "1. 切换开发者签名\n2. 验证自动公证" {
		t.Fatalf("unexpected note[0] on B: %+v", notesB[0])
	}
	if notesB[1].ID != note2.ID || notesB[1].Title != "临时配置" || notesB[1].Content != "SERVER_PORT=8090" {
		t.Fatalf("unexpected note[1] on B: %+v", notesB[1])
	}

	// 设备 B 调整排序、修改便签 2 内容并删除便签 1，同步回设备 A
	if err := devB.hist.ReorderScratchNotes(ctx, []string{note2.ID, notesB[0].ID}); err != nil {
		t.Fatalf("ReorderScratchNotes(B) error = %v", err)
	}
	if _, err := devB.hist.UpdateScratchNote(ctx, note2.ID, "临时配置", "SERVER_PORT=9090\nENV=prod"); err != nil {
		t.Fatalf("UpdateScratchNote(B note2) error = %v", err)
	}
	if err := devB.hist.DeleteScratchNote(ctx, notesB[0].ID); err != nil {
		t.Fatalf("DeleteScratchNote(B note0) error = %v", err)
	}
	if _, err := devB.engine.TriggerSyncNow(ctx); err != nil {
		t.Fatalf("TriggerSyncNow(B 2) error = %v", err)
	}
	if _, err := devA.engine.TriggerSyncNow(ctx); err != nil {
		t.Fatalf("TriggerSyncNow(A 2) error = %v", err)
	}

	notesAAfter, err := devA.hist.ListScratchNotes(ctx)
	if err != nil || len(notesAAfter) != 1 {
		t.Fatalf("expected 1 remaining note on A after remote delete, got %+v err=%v", notesAAfter, err)
	}
	if notesAAfter[0].ID != note2.ID || notesAAfter[0].Content != "SERVER_PORT=9090\nENV=prod" {
		t.Fatalf("unexpected remaining note on A: %+v", notesAAfter[0])
	}
}
