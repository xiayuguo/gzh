package wechat

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func mockServer(t *testing.T, handler func(path string, r *http.Request) any) (*Client, *[]string) {
	t.Helper()
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/cgi-bin/stable_token" {
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "tok-1", "expires_in": 7200})
			return
		}
		res := handler(r.URL.Path, r)
		_ = json.NewEncoder(w).Encode(res)
	}))
	t.Cleanup(srv.Close)

	c, err := NewClient(Config{
		AppID:     "wx-test",
		AppSecret: "secret-test",
		APIBase:   srv.URL,
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	return c, &paths
}

func TestListAndTokenRelay(t *testing.T) {
	var tokenHeader string
	tokenSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokenHeader = r.Header.Get("X-Proxy-Token")
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "relay-tok", "expires_in": 7200})
	}))
	defer tokenSrv.Close()

	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/cgi-bin/draft/batchget" {
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
		if r.URL.Query().Get("access_token") != "relay-tok" {
			t.Fatalf("unexpected token %s", r.URL.Query().Get("access_token"))
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"total_count": 3,
			"item_count":  1,
			"item": []any{
				map[string]any{
					"media_id":    "draft-1",
					"update_time": 123,
					"content": map[string]any{
						"news_item": []any{
							map[string]any{"title": "第一篇"},
							map[string]any{"title": "第二篇"},
						},
					},
				},
			},
		})
	}))
	defer apiSrv.Close()

	c, err := NewClient(Config{
		AppID:      "wx-test",
		AppSecret:  "secret",
		APIBase:    apiSrv.URL,
		TokenURL:   tokenSrv.URL + "/token",
		ProxyToken: "my-proxy-secret",
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	res, err := c.List(context.Background(), 1, 10)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if tokenHeader != "my-proxy-secret" {
		t.Fatalf("expected X-Proxy-Token header on relay, got %q", tokenHeader)
	}
	if len(res.Items) != 2 || res.Items[0].Title != "第一篇" || res.Items[1].Index != 1 {
		t.Fatalf("unexpected items: %+v", res.Items)
	}
	if res.NextOffset == nil || *res.NextOffset != 2 {
		t.Fatalf("expected nextOffset 2, got %v", res.NextOffset)
	}
}

func TestCreateUploadsCoverAndBodyImages(t *testing.T) {
	dir := t.TempDir()
	cover := filepath.Join(dir, "cover.png")
	bodyImg := filepath.Join(dir, "pic.png")
	if err := os.WriteFile(cover, []byte("fake-png-cover"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bodyImg, []byte("fake-png-body"), 0o644); err != nil {
		t.Fatal(err)
	}

	var uploadedBody int
	c, _ := mockServer(t, func(path string, r *http.Request) any {
		switch path {
		case "/cgi-bin/material/add_material":
			return map[string]any{"media_id": "cover-media-id"}
		case "/cgi-bin/media/uploadimg":
			uploadedBody++
			return map[string]any{"url": "http://mmbiz.qpic.cn/mmbiz_png/uploaded"}
		case "/cgi-bin/draft/add":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			arts := body["articles"].([]any)
			first := arts[0].(map[string]any)
			content := first["content"].(string)
			if !strings.Contains(content, "https://mmbiz.qpic.cn/mmbiz_png/uploaded") {
				t.Fatalf("expected upgraded wechat image url, got %s", content)
			}
			return map[string]any{"media_id": "created-1"}
		default:
			t.Fatalf("unexpected path: %s", path)
			return nil
		}
	})

	ref, err := c.Create(context.Background(), &Article{
		Title:      "测试",
		HTML:       `<p><img src="` + bodyImg + `"><img src="https://mmbiz.qpic.cn/existing"></p>`,
		CoverPath:  cover,
		AssetsRoot: dir,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if ref.ID != "created-1" || uploadedBody != 1 {
		t.Fatalf("unexpected ref=%+v uploadedBody=%d", ref, uploadedBody)
	}
}

func TestDeleteGuardsTitleAndMultiArticle(t *testing.T) {
	c, paths := mockServer(t, func(path string, _ *http.Request) any {
		if path == "/cgi-bin/draft/get" {
			return map[string]any{
				"news_item": []any{
					map[string]any{"title": "头条"},
					map[string]any{"title": "次条"},
				},
			}
		}
		if path == "/cgi-bin/draft/delete" {
			return map[string]any{"errcode": 0, "errmsg": "ok"}
		}
		t.Fatalf("unexpected path: %s", path)
		return nil
	})

	_, err := c.Delete(context.Background(), "draft-1", "错标题", false)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Code != "DELETE_TITLE_MISMATCH" {
		t.Fatalf("expected DELETE_TITLE_MISMATCH, got %v", err)
	}

	_, err = c.Delete(context.Background(), "draft-1", "头条", false)
	if !errors.As(err, &apiErr) || apiErr.Code != "MULTI_ARTICLE_DRAFT" {
		t.Fatalf("expected MULTI_ARTICLE_DRAFT, got %v", err)
	}
	for _, p := range *paths {
		if p == "/cgi-bin/draft/delete" {
			t.Fatal("draft/delete should not have been called yet")
		}
	}

	res, err := c.Delete(context.Background(), "draft-1", "头条", true)
	if err != nil {
		t.Fatalf("Delete with all=true: %v", err)
	}
	if !res.Deleted || res.ArticleCount != 2 || res.Title != "头条" {
		t.Fatalf("unexpected delete result: %+v", res)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestNetworkFailuresKeepEndpointAndHideCredentials(t *testing.T) {
	client, err := NewClient(Config{
		AppID: "wx-test", AppSecret: "fake-app-secret",
		APIBase: "https://fake-user:fake-password@example.test",
		HTTPClient: &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if req.URL.Path == "/cgi-bin/stable_token" {
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{"access_token":"fake-access-token"}`)),
				}, nil
			}
			return nil, errors.New("synthetic transport failure mentioning fake-proxy-credential")
		})},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = client.List(context.Background(), 0, 1)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Code != "WECHAT_NETWORK" || !strings.Contains(apiErr.Error(), "/cgi-bin/draft/batchget") {
		t.Fatalf("expected contextual network error, got %v", err)
	}
	report, err := json.Marshal(client.Doctor(context.Background()))
	if err != nil {
		t.Fatal(err)
	}
	for _, output := range []string{apiErr.Error(), string(report)} {
		for _, secret := range []string{"fake-user", "fake-password", "fake-proxy-credential", "fake-access-token", "fake-app-secret"} {
			if strings.Contains(output, secret) {
				t.Errorf("diagnostic contains synthetic credential %q: %s", secret, output)
			}
		}
	}
}

func TestProviderErrorCodeDoesNotExposeFreeText(t *testing.T) {
	c, _ := mockServer(t, func(_ string, _ *http.Request) any {
		return map[string]any{"errcode": "48001", "errmsg": "synthetic proxy detail fake-proxy-credential"}
	})
	_, err := c.List(context.Background(), 0, 1)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Code != "48001" || !strings.Contains(err.Error(), errorHints["48001"]) {
		t.Fatalf("expected the provider error code and local hint, got %v", err)
	}
	if strings.Contains(err.Error(), "fake-proxy-credential") {
		t.Errorf("error exposed synthetic proxy credential: %v", err)
	}
}

func TestTokenExpiryRetriesOnce(t *testing.T) {
	var draftCalls, tokenCalls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/cgi-bin/stable_token":
			tokenCalls++
			_, _ = io.WriteString(w, `{"access_token":"tok-1","expires_in":7200}`)
		case "/cgi-bin/draft/batchget":
			draftCalls++
			if draftCalls == 1 {
				_, _ = io.WriteString(w, `{"errcode":40001,"errmsg":"invalid credential"}`)
				return
			}
			_, _ = io.WriteString(w, `{"total_count":0,"item_count":0,"item":[]}`)
		default:
			t.Fatalf("unexpected path: %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	c, err := NewClient(Config{AppID: "wx-test", AppSecret: "secret", APIBase: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	res, err := c.List(context.Background(), 0, 1)
	if err != nil {
		t.Fatalf("List after expired token: %v", err)
	}
	if draftCalls != 2 || tokenCalls != 2 {
		t.Fatalf("expected one retry, got draftCalls=%d tokenCalls=%d", draftCalls, tokenCalls)
	}
	if res.Total != 0 {
		t.Fatalf("unexpected result after retry: %+v", res)
	}
}

func TestBodyImageRejectsSymlinkOutsideArticleDir(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	image := filepath.Join(outside, "pic.png")
	if err := os.WriteFile(image, []byte("fake-png"), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "pic.png")
	if err := os.Symlink(image, link); err != nil {
		t.Fatal(err)
	}

	_, err := loadBodyImage(link, root)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Code != "IMAGE_SOURCE" {
		t.Fatalf("expected IMAGE_SOURCE for symlink escape, got %v", err)
	}
}

func TestUpdatePreservesUntouchedMetadata(t *testing.T) {
	var updated map[string]any
	c, _ := mockServer(t, func(path string, r *http.Request) any {
		switch path {
		case "/cgi-bin/draft/get":
			return map[string]any{
				"update_time": 123,
				"news_item": []any{map[string]any{
					"title":                 "标题",
					"content":               "<p>旧正文</p>",
					"author":                "作者",
					"digest":                "摘要",
					"thumb_media_id":        "thumb-1",
					"need_open_comment":     1,
					"only_fans_can_comment": 0,
					"content_source_url":    "https://example.com/source",
				}},
			}
		case "/cgi-bin/draft/update":
			if err := json.NewDecoder(r.Body).Decode(&updated); err != nil {
				t.Fatal(err)
			}
			return map[string]any{"errcode": 0}
		default:
			t.Fatalf("unexpected path: %s", path)
			return nil
		}
	})

	_, err := c.Update(context.Background(), DraftRef{ID: "draft-1", Index: 0}, nil, &Article{HTML: "<p>新正文</p>"})
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	payload, _ := updated["articles"].(map[string]any)
	for key, want := range map[string]any{
		"author":             "作者",
		"digest":             "摘要",
		"thumb_media_id":     "thumb-1",
		"content_source_url": "https://example.com/source",
	} {
		if payload[key] != want {
			t.Errorf("payload[%q] = %v, want %v", key, payload[key], want)
		}
	}
	if value, ok := payload["need_open_comment"].(float64); !ok || value != 1 {
		t.Errorf("need_open_comment = %v, want 1", payload["need_open_comment"])
	}
}
