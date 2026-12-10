package syncer

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xiayuguo/gzh/internal/article"
	"github.com/xiayuguo/gzh/internal/wechat"
)

type fakeStore struct {
	creates  int
	updates  int
	art      *wechat.Article
	readback *wechat.Article
	err      error
}

func (f *fakeStore) Get(_ context.Context, _ string, _ int) (*wechat.Article, error) {
	art := f.art
	if f.readback != nil {
		art = f.readback
	}
	cp := *art
	return &cp, nil
}

func (f *fakeStore) Create(_ context.Context, a *wechat.Article) (*wechat.DraftRef, error) {
	f.creates++
	if f.err != nil {
		return nil, f.err
	}
	cp := *a
	f.art = &cp
	return &wechat.DraftRef{ID: "draft-1", Index: 0}, nil
}

func (f *fakeStore) Update(_ context.Context, ref wechat.DraftRef, expected *wechat.Article, a *wechat.Article) (*wechat.DraftRef, error) {
	if expected == nil {
		return nil, errors.New("expected snapshot missing")
	}
	f.updates++
	cp := *a
	f.art = &cp
	return &ref, nil
}

func TestPushCreateUpdateConflictAndPull(t *testing.T) {
	dir := t.TempDir()
	htmlFile := filepath.Join(dir, "article.html")
	_ = os.WriteFile(htmlFile, []byte(`<html><head><title>测试</title></head><body><article><h1>测试</h1><p>初稿</p></article></body></html>`), 0o644)

	store := &fakeStore{}
	ctx := context.Background()

	st, err := PushDir(ctx, store, "wx-acc", dir, article.Options{})
	if err != nil || st.Status != "synced" || store.creates != 1 {
		t.Fatalf("first push failed: st=%+v err=%v", st, err)
	}

	// Repeating identical push skips write.
	_, err = PushDir(ctx, store, "wx-acc", dir, article.Options{})
	if err != nil || store.updates != 0 {
		t.Fatalf("expected skip on identical push, updates=%d err=%v", store.updates, err)
	}

	// Local edit triggers in-place update.
	_ = os.WriteFile(htmlFile, []byte(`<html><head><title>测试</title></head><body><article><h1>测试</h1><p>修改后</p></article></body></html>`), 0o644)
	_, err = PushDir(ctx, store, "wx-acc", dir, article.Options{})
	if err != nil || store.updates != 1 || !strings.Contains(store.art.HTML, "修改后") {
		t.Fatalf("update push failed: updates=%d err=%v", store.updates, err)
	}

	// Remote edit triggers conflict.
	store.art.HTML = `<p>后台手改</p>`
	_, err = PushDir(ctx, store, "wx-acc", dir, article.Options{})
	if err == nil || !strings.Contains(err.Error(), "已变化") {
		t.Fatalf("expected conflict error, got %v", err)
	}

	// Different account rejected.
	_, err = PushDir(ctx, store, "wx-other", dir, article.Options{})
	if err == nil || !strings.Contains(err.Error(), "其他公众号账号") {
		t.Fatalf("expected account mismatch error, got %v", err)
	}

	// Pull into new dir works.
	pulledDir := filepath.Join(dir, "pulled")
	_, err = Pull(ctx, store, "wx-acc", wechat.DraftRef{ID: "draft-1", Index: 0}, pulledDir)
	if err != nil {
		t.Fatalf("Pull failed: %v", err)
	}
	raw, _ := os.ReadFile(filepath.Join(pulledDir, "article.html"))
	if !strings.Contains(string(raw), "后台手改") {
		t.Fatalf("pulled html missing remote content: %s", string(raw))
	}
}

func TestUncertainCreateKeepsPending(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "article.html"), []byte(`<article><h1>测试</h1><p>正文</p></article>`), 0o644)

	store := &fakeStore{err: errors.New("network lost")}
	_, err := PushDir(context.Background(), store, "wx-acc", dir, article.Options{})
	if err == nil || !strings.Contains(err.Error(), "待核实") {
		t.Fatalf("expected pending error, got %v", err)
	}
	_, err = PushDir(context.Background(), store, "wx-acc", dir, article.Options{})
	if err == nil || !strings.Contains(err.Error(), "待核实") || store.creates != 1 {
		t.Fatalf("second push should not re-submit create: creates=%d err=%v", store.creates, err)
	}
}

func TestPullKeepsExistingDirectory(t *testing.T) {
	dir := t.TempDir()
	store := &fakeStore{art: &wechat.Article{Title: "测试", HTML: "<p>正文</p>"}}
	_, err := Pull(t.Context(), store, "wx-acc", wechat.DraftRef{ID: "draft-1"}, dir)
	if !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected existing destination error, got %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("existing empty directory changed: entries=%v err=%v", entries, err)
	}
}

func TestPullPublishesSingleCompleteDirectory(t *testing.T) {
	parent := t.TempDir()
	dir := filepath.Join(parent, "pulled")
	store := &fakeStore{art: &wechat.Article{Title: "测试", HTML: "<p>正文</p>"}}
	ref := wechat.DraftRef{ID: "draft-1", Index: 1}

	start := make(chan struct{})
	results := make(chan error, 2)
	ctx := t.Context()
	for range 2 {
		go func() {
			<-start
			_, err := Pull(ctx, store, "wx-acc", ref, dir)
			results <- err
		}()
	}
	close(start)

	var successful int
	for range 2 {
		if err := <-results; err == nil {
			successful++
		} else if !errors.Is(err, os.ErrExist) {
			t.Errorf("unexpected competing pull error: %v", err)
		}
	}
	if successful != 1 {
		t.Fatalf("successful pulls = %d, want 1", successful)
	}
	wantState := State{
		Transport: "api",
		Account:   "wx-acc",
		ID:        ref.ID,
		Index:     ref.Index,
		Status:    "synced",
		Version:   articleVersion(store.art),
	}
	state, err := readState(dir)
	if err != nil || state == nil || *state != wantState {
		t.Fatalf("unexpected sidecar: state=%+v err=%v", state, err)
	}
	for _, name := range []string{"article.html", "article.md"} {
		file, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || !strings.Contains(string(file), "正文") {
			t.Errorf("missing pulled body in %s, err=%v", name, err)
		}
	}
	entries, err := os.ReadDir(parent)
	if err != nil || len(entries) != 1 || entries[0].Name() != "pulled" {
		t.Fatalf("unexpected destination parent contents: entries=%v err=%v", entries, err)
	}
}

func TestPullCleansStagedArticleOnBindingFailure(t *testing.T) {
	parent := t.TempDir()
	target := filepath.Join(parent, "pulled")
	art := &wechat.Article{Title: "测试", HTML: "<p>正文</p>"}
	bindingErr := errors.New("binding write failed")
	err := writePulledDir(target, art, func(staged string) error {
		if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("destination visible before binding was saved: %v", err)
		}
		for _, name := range []string{"article.html", "article.md"} {
			if _, err := os.Stat(filepath.Join(staged, name)); err != nil {
				t.Errorf("missing staged %s: %v", name, err)
			}
		}
		return bindingErr
	})
	if !errors.Is(err, bindingErr) {
		t.Fatalf("expected binding failure, got %v", err)
	}
	entries, err := os.ReadDir(parent)
	if err != nil || len(entries) != 0 {
		t.Fatalf("failed pull left directories: entries=%v err=%v", entries, err)
	}
}

func TestPullRefusesDestinationCreatedDuringStaging(t *testing.T) {
	parent := t.TempDir()
	target := filepath.Join(parent, "pulled")
	art := &wechat.Article{Title: "测试", HTML: "<p>正文</p>"}
	err := writePulledDir(target, art, func(staged string) error {
		if err := saveState(staged, &State{ID: "draft-1"}); err != nil {
			return err
		}
		return os.Mkdir(target, 0o755)
	})
	if !errors.Is(err, os.ErrExist) {
		t.Fatalf("expected existing destination error, got %v", err)
	}
	entries, err := os.ReadDir(target)
	if err != nil || len(entries) != 0 {
		t.Fatalf("destination was replaced: entries=%v err=%v", entries, err)
	}
	entries, err = os.ReadDir(parent)
	if err != nil || len(entries) != 1 || entries[0].Name() != "pulled" {
		t.Fatalf("failed pull left directories: entries=%v err=%v", entries, err)
	}
}

func TestPushRefusesConcurrentWriter(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "article.html"), []byte(`<article><h1>测试</h1><p>正文</p></article>`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, LockFileName), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	store := &fakeStore{}
	_, err := PushDir(t.Context(), store, "wx-acc", dir, article.Options{})
	if err == nil || !strings.Contains(err.Error(), "同步锁") {
		t.Fatalf("expected sync lock error, got %v", err)
	}
	if store.creates != 0 {
		t.Fatalf("concurrent push reached the API: creates=%d", store.creates)
	}
}

func TestPushReadbackMismatchKeepsPending(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "article.html"), []byte(`<article><h1>测试</h1><p>正文</p></article>`), 0o644); err != nil {
		t.Fatal(err)
	}
	store := &fakeStore{readback: &wechat.Article{Title: "测试", HTML: "<p>远端返回了不同正文</p>"}}
	_, err := PushDir(t.Context(), store, "wx-acc", dir, article.Options{})
	if err == nil || !strings.Contains(err.Error(), "写入尚未核实") {
		t.Fatalf("expected pending error from readback mismatch, got %v", err)
	}
	state, stateErr := readState(dir)
	if stateErr != nil || state == nil || state.Status != "pending" || state.ID != "draft-1" {
		t.Fatalf("expected pending state with draft id, got state=%+v err=%v", state, stateErr)
	}
}

func TestPushConfirmedRejectionReleasesPending(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "article.html"), []byte(`<article><h1>测试</h1><p>正文</p></article>`), 0o644); err != nil {
		t.Fatal(err)
	}
	unchanged := true
	store := &fakeStore{err: &wechat.APIError{Code: "48001", Message: "api unauthorized", DraftUnchanged: &unchanged}}
	_, err := PushDir(t.Context(), store, "wx-acc", dir, article.Options{})
	if err == nil {
		t.Fatal("expected rejection error")
	}
	if _, stateErr := os.Stat(filepath.Join(dir, StateFileName)); !errors.Is(stateErr, os.ErrNotExist) {
		t.Fatalf("confirmed rejection left pending state behind: %v", stateErr)
	}

	store.err = nil
	if _, err := PushDir(t.Context(), store, "wx-acc", dir, article.Options{}); err != nil {
		t.Fatalf("corrected retry failed: %v", err)
	}
	if store.creates != 2 {
		t.Fatalf("expected one rejected and one successful create, got %d", store.creates)
	}
}
