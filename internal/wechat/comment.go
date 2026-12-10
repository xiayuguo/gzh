package wechat

import (
	"context"
	"strings"
)

// CommentList calls /cgi-bin/comment/list.
// commentType: 0 = all, 1 = normal, 2 = elected.
func (c *Client) CommentList(ctx context.Context, msgDataID int64, index, begin, count, commentType int) (map[string]any, error) {
	if msgDataID <= 0 {
		return nil, newErr("INVALID_TARGET", "需要提供有效的 msg_data_id。", boolPtr(true))
	}
	if index < 0 || begin < 0 || count < 1 || count > 50 {
		return nil, newErr("INVALID_PAGINATION", "index/begin 须为非负整数，count 范围为 1–50。", boolPtr(true))
	}
	return c.callJSON(ctx, "/cgi-bin/comment/list", map[string]any{
		"msg_data_id": msgDataID,
		"index":       index,
		"begin":       begin,
		"count":       count,
		"type":        commentType,
	}, nil)
}

// CommentReply calls /cgi-bin/comment/reply/add.
func (c *Client) CommentReply(ctx context.Context, msgDataID int64, index int, userCommentID int64, content string) (map[string]any, error) {
	if msgDataID <= 0 || userCommentID <= 0 || strings.TrimSpace(content) == "" {
		return nil, newErr("INVALID_PARAMS", "回复留言需要有效的 msg_data_id、user_comment_id 和回复内容。", boolPtr(true))
	}
	return c.callJSON(ctx, "/cgi-bin/comment/reply/add", map[string]any{
		"msg_data_id":     msgDataID,
		"index":           index,
		"user_comment_id": userCommentID,
		"content":         content,
	}, nil)
}

// CommentAction performs markelect, unmarkelect, delete, or delete-reply on a comment.
func (c *Client) CommentAction(ctx context.Context, action string, msgDataID int64, index int, userCommentID int64) (map[string]any, error) {
	endpoints := map[string]string{
		"markelect":    "/cgi-bin/comment/markelect",
		"unmarkelect":  "/cgi-bin/comment/unmarkelect",
		"delete":       "/cgi-bin/comment/delete",
		"delete-reply": "/cgi-bin/comment/reply/delete",
	}
	apiPath, ok := endpoints[action]
	if !ok {
		return nil, newErr("INVALID_ACTION", "支持的留言操作：markelect, unmarkelect, delete, delete-reply。", boolPtr(true))
	}
	if msgDataID <= 0 || userCommentID <= 0 {
		return nil, newErr("INVALID_PARAMS", "需要有效的 msg_data_id 和 user_comment_id。", boolPtr(true))
	}
	return c.callJSON(ctx, apiPath, map[string]any{
		"msg_data_id":     msgDataID,
		"index":           index,
		"user_comment_id": userCommentID,
	}, nil)
}
