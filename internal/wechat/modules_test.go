package wechat

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMaterialPublishStatsCommentAndDoctor(t *testing.T) {
	c, _ := mockServer(t, func(path string, _ *http.Request) any {
		switch path {
		case "/cgi-bin/material/get_materialcount":
			return map[string]any{"image_count": 12, "voice_count": 0, "video_count": 1, "news_count": 0}
		case "/cgi-bin/material/batchget_material":
			return map[string]any{"total_count": 1, "item_count": 1, "item": []any{map[string]any{"media_id": "m1", "name": "a.png"}}}
		case "/cgi-bin/material/del_material":
			return map[string]any{"errcode": 0, "errmsg": "ok"}
		case "/cgi-bin/freepublish/batchget":
			return map[string]any{
				"total_count": 1, "item_count": 1,
				"item": []any{map[string]any{
					"article_id": "art-1",
					"content":    map[string]any{"news_item": []any{map[string]any{"title": "已发文章", "url": "https://mp.weixin.qq.com/s/abc"}}},
				}},
			}
		case "/cgi-bin/freepublish/submit":
			return map[string]any{"errcode": 0, "publish_id": "pub-1"}
		case "/datacube/getusersummary":
			return map[string]any{"errcode": 48001, "errmsg": "api unauthorized"}
		case "/cgi-bin/comment/list":
			return map[string]any{"errcode": 0, "total": 2, "comment": []any{}}
		case "/cgi-bin/comment/reply/add":
			return map[string]any{"errcode": 0, "errmsg": "ok"}
		case "/cgi-bin/draft/batchget":
			return map[string]any{"total_count": 0, "item_count": 0, "item": []any{}}
		case "/cgi-bin/openapi/quota/get":
			return map[string]any{"errcode": 0, "quota": map[string]any{"daily_limit": 5000, "remain": 4999}}
		default:
			t.Fatalf("unexpected path: %s", path)
			return nil
		}
	})

	ctx := context.Background()

	mc, err := c.MaterialCount(ctx)
	if err != nil || mc.ImageCount != 12 {
		t.Fatalf("MaterialCount: %+v err=%v", mc, err)
	}
	ml, err := c.MaterialList(ctx, "image", 0, 10)
	if err != nil || len(ml.Items) != 1 || ml.Items[0].MediaID != "m1" {
		t.Fatalf("MaterialList: %+v err=%v", ml, err)
	}
	if _, err := c.MaterialDelete(ctx, "m1"); err != nil {
		t.Fatalf("MaterialDelete: %v", err)
	}

	pl, err := c.PublishList(ctx, 0, 5, true)
	if err != nil || len(pl.Items) != 1 || pl.Items[0].ArticleID != "art-1" {
		t.Fatalf("PublishList: %+v err=%v", pl, err)
	}
	ps, err := c.PublishSubmit(ctx, "draft-1")
	if err != nil || ps.PublishID != "pub-1" {
		t.Fatalf("PublishSubmit: %+v err=%v", ps, err)
	}

	if _, err := c.Stats(ctx, "user-summary", "bad-date", "2026-12-09"); err == nil {
		t.Fatal("expected date validation error")
	}

	if _, err := c.CommentList(ctx, 1001, 0, 0, 20, 0); err != nil {
		t.Fatalf("CommentList: %v", err)
	}
	if _, err := c.CommentReply(ctx, 1001, 0, 2002, "谢谢支持"); err != nil {
		t.Fatalf("CommentReply: %v", err)
	}

	report := c.Doctor(ctx)
	if !report.TokenOK || len(report.Capabilities) != 5 {
		t.Fatalf("unexpected doctor report: %+v", report)
	}
	if report.Capabilities[3].Status != "unauthorized" {
		t.Fatalf("expected stats capability to be unauthorized, got %+v", report.Capabilities[3])
	}
}

func TestMaterialDeleteRequiresReceipt(t *testing.T) {
	for _, tt := range []struct {
		name string
		body string
		code string
	}{
		{name: "ok", body: `{"errcode":0}`},
		{name: "string code", body: `{"errcode":"0"}`},
		{name: "missing", body: `{}`, code: "DELETE_OUTCOME_UNKNOWN"},
		{name: "null", body: `{"errcode":null}`, code: "DELETE_OUTCOME_UNKNOWN"},
		{name: "bool", body: `{"errcode":false}`, code: "DELETE_OUTCOME_UNKNOWN"},
		{name: "fraction", body: `{"errcode":0.5}`, code: "DELETE_OUTCOME_UNKNOWN"},
		{name: "underflow", body: `{"errcode":1e-9999}`, code: "DELETE_OUTCOME_UNKNOWN"},
		{name: "malformed", body: `not JSON`, code: "DELETE_OUTCOME_UNKNOWN"},
		{name: "rejected", body: `{"errcode":40007}`, code: "40007"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			const target = "material-synthetic"
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/cgi-bin/stable_token" {
					_, _ = io.WriteString(w, `{"access_token":"test"}`)
					return
				}
				_, _ = io.WriteString(w, tt.body)
			}))
			defer srv.Close()
			c, err := NewClient(Config{AppID: "wx-test", AppSecret: "test", APIBase: srv.URL})
			if err != nil {
				t.Fatal(err)
			}
			res, err := c.MaterialDelete(context.Background(), target)
			if tt.code == "" {
				if err != nil || res == nil || !res.Deleted || res.MediaID != target {
					t.Fatalf("expected deletion confirmed for target, got %+v, %v", res, err)
				}
				return
			}
			var apiErr *APIError
			if res != nil || !errors.As(err, &apiErr) || apiErr.Code != tt.code {
				t.Fatalf("expected deletion error %s, got %+v, %v", tt.code, res, err)
			}
			if tt.code == "DELETE_OUTCOME_UNKNOWN" && !strings.Contains(err.Error(), target) {
				t.Errorf("unknown outcome should identify the target: %v", err)
			}
		})
	}
}
