package wechat

import (
	"context"
	"math"
	"strings"
)

// PublishedSummary represents one article in a published record.
type PublishedSummary struct {
	ArticleID string `json:"articleId"`
	Index     int    `json:"index"`
	Title     string `json:"title"`
	Author    string `json:"author,omitempty"`
	Digest    string `json:"digest,omitempty"`
	URL       string `json:"url,omitempty"`
	IsDeleted bool   `json:"isDeleted,omitempty"`
	UpdatedAt int64  `json:"updatedAt,omitempty"`
}

// PublishListResult is the paginated output of PublishList.
type PublishListResult struct {
	Items      []PublishedSummary `json:"items"`
	Offset     int                `json:"offset"`
	Count      int                `json:"count"`
	Total      int                `json:"total"`
	NextOffset *int               `json:"nextOffset"`
}

// PublishSubmitResult reports a submitted publish task.
type PublishSubmitResult struct {
	PublishID string `json:"publishId"`
	MsgDataID string `json:"msgDataId,omitempty"`
}

// PublishDeleteResult reports a deleted published article.
type PublishDeleteResult struct {
	ArticleID string `json:"articleId"`
	Index     *int   `json:"index,omitempty"`
	All       bool   `json:"all,omitempty"`
	Deleted   bool   `json:"deleted"`
}

// PublishList calls /cgi-bin/freepublish/batchget.
func (c *Client) PublishList(ctx context.Context, offset, count int, noContent bool) (*PublishListResult, error) {
	if offset < 0 || count < 1 || count > 20 {
		return nil, newErr("INVALID_PAGINATION", "offset 须为非负整数，count 须为 1 到 20 的整数。", boolPtr(true))
	}
	nc := 0
	if noContent {
		nc = 1
	}
	res, err := c.callJSON(ctx, "/cgi-bin/freepublish/batchget", map[string]any{
		"offset":     offset,
		"count":      count,
		"no_content": nc,
	}, nil)
	if err != nil {
		return nil, err
	}
	rawItems, _ := res["item"].([]any)
	consumed := int(floatOr(res["item_count"], float64(len(rawItems))))
	total := int(floatOr(res["total_count"], float64(offset+consumed)))

	items := make([]PublishedSummary, 0, len(rawItems))
	for _, entry := range rawItems {
		pub, _ := entry.(map[string]any)
		artID := strOr(pub["article_id"])
		updatedAt := int64(floatOr(pub["update_time"], 0))
		content, _ := pub["content"].(map[string]any)
		newsItems, _ := content["news_item"].([]any)
		for idx, rawArt := range newsItems {
			art, _ := rawArt.(map[string]any)
			isDel, _ := art["is_deleted"].(bool)
			items = append(items, PublishedSummary{
				ArticleID: artID,
				Index:     idx,
				Title:     strOr(art["title"]),
				Author:    strOr(art["author"]),
				Digest:    strOr(art["digest"]),
				URL:       strOr(art["url"]),
				IsDeleted: isDel,
				UpdatedAt: updatedAt,
			})
		}
	}
	var nextOffset *int
	if consumed > 0 && offset+consumed < total {
		n := offset + consumed
		nextOffset = &n
	}
	return &PublishListResult{
		Items:      items,
		Offset:     offset,
		Count:      count,
		Total:      total,
		NextOffset: nextOffset,
	}, nil
}

// PublishGet calls /cgi-bin/freepublish/getarticle.
func (c *Client) PublishGet(ctx context.Context, articleID string) (map[string]any, error) {
	if strings.TrimSpace(articleID) == "" {
		return nil, newErr("INVALID_TARGET", "需要提供已发布文章的 article_id。", boolPtr(true))
	}
	return c.callJSON(ctx, "/cgi-bin/freepublish/getarticle", map[string]any{"article_id": articleID}, nil)
}

// PublishSubmit calls /cgi-bin/freepublish/submit to publish an existing draft.
func (c *Client) PublishSubmit(ctx context.Context, mediaID string) (*PublishSubmitResult, error) {
	if strings.TrimSpace(mediaID) == "" {
		return nil, newErr("INVALID_TARGET", "提交发布需要提供草稿 media_id。", boolPtr(true))
	}
	res, err := c.callJSON(ctx, "/cgi-bin/freepublish/submit", map[string]any{"media_id": mediaID}, nil)
	if err != nil {
		return nil, err
	}
	return &PublishSubmitResult{
		PublishID: strOr(res["publish_id"]),
		MsgDataID: strOr(res["msg_data_id"]),
	}, nil
}

// PublishStatus calls /cgi-bin/freepublish/get to query publish status.
func (c *Client) PublishStatus(ctx context.Context, publishID string) (map[string]any, error) {
	if strings.TrimSpace(publishID) == "" {
		return nil, newErr("INVALID_TARGET", "查询发布状态需要提供 publish_id。", boolPtr(true))
	}
	return c.callJSON(ctx, "/cgi-bin/freepublish/get", map[string]any{"publish_id": publishID}, nil)
}

// PublishDelete removes one listed article by its zero-based index, or an entire record when all is true.
func (c *Client) PublishDelete(ctx context.Context, articleID string, index *int, all bool) (*PublishDeleteResult, error) {
	if strings.TrimSpace(articleID) == "" {
		return nil, newErr("INVALID_TARGET", "删除已发布文章需要提供 article_id。", boolPtr(true))
	}
	if (index != nil) == all {
		return nil, newErr("INVALID_TARGET", "请指定一个从 0 开始的 index，或明确选择删除整组。", boolPtr(true))
	}

	// WeChat reserves zero for group deletion and numbers individual articles from one.
	apiIndex := 0
	if index != nil {
		if *index < 0 || *index == math.MaxInt {
			return nil, newErr("INVALID_TARGET", "已发布文章的 index 超出有效范围。", boolPtr(true))
		}
		apiIndex = *index + 1
	}
	body := map[string]any{"article_id": articleID, "index": apiIndex}
	if err := c.deleteWithReceipt(ctx, "/cgi-bin/freepublish/delete", articleID, body); err != nil {
		return nil, err
	}
	return &PublishDeleteResult{ArticleID: articleID, Index: index, All: all, Deleted: true}, nil
}
