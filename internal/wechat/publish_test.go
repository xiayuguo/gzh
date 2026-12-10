package wechat

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"
)

func TestPublishListIndexIsSafeDeleteTarget(t *testing.T) {
	var deleteIndexes []int
	c, _ := mockServer(t, func(path string, r *http.Request) any {
		switch path {
		case "/cgi-bin/freepublish/batchget":
			return map[string]any{
				"total_count": 1,
				"item_count":  1,
				"item": []any{map[string]any{
					"article_id": "art-1",
					"content": map[string]any{"news_item": []any{
						map[string]any{"title": "第一篇"},
						map[string]any{"title": "第二篇"},
					}},
				}},
			}
		case "/cgi-bin/freepublish/delete":
			var body struct {
				Index int `json:"index"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			deleteIndexes = append(deleteIndexes, body.Index)
			return map[string]any{"errcode": 0}
		default:
			t.Fatalf("unexpected path: %s", path)
			return nil
		}
	})

	ctx := context.Background()
	page, err := c.PublishList(ctx, 0, 20, true)
	if err != nil || len(page.Items) != 2 {
		t.Fatalf("PublishList: %+v err=%v", page, err)
	}
	if page.Items[1].Index != 1 {
		t.Fatalf("second list item index = %d, want 1", page.Items[1].Index)
	}

	// The exact index returned by publish_list must delete that one article.
	res, err := c.PublishDelete(ctx, page.Items[1].ArticleID, &page.Items[1].Index, false)
	if err != nil || !res.Deleted || res.Index == nil || *res.Index != 1 {
		t.Fatalf("PublishDelete single: %+v err=%v", res, err)
	}

	// Deleting the whole record requires the explicit all flag.
	if _, err := c.PublishDelete(ctx, page.Items[1].ArticleID, nil, true); err != nil {
		t.Fatalf("PublishDelete all: %v", err)
	}
	if want := []int{2, 0}; !slices.Equal(deleteIndexes, want) {
		t.Fatalf("delete indexes sent = %v, want %v", deleteIndexes, want)
	}

	// Ambiguous or missing scope is rejected before any delete request.
	if _, err := c.PublishDelete(ctx, "art-1", nil, false); err == nil {
		t.Fatal("expected rejection when neither index nor all is set")
	}
	index := 0
	if _, err := c.PublishDelete(ctx, "art-1", &index, true); err == nil {
		t.Fatal("expected rejection when index and all are both set")
	}
	if len(deleteIndexes) != 2 {
		t.Fatalf("invalid scope reached the API: %v", deleteIndexes)
	}
}
