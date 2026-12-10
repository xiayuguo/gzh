package wechat

import (
	"context"
	"net/url"
	"strings"
)

var validMaterialTypes = map[string]bool{
	"image": true,
	"voice": true,
	"video": true,
	"news":  true,
}

// MaterialCountResult reports permanent material counts by type.
type MaterialCountResult struct {
	VoiceCount int `json:"voiceCount"`
	VideoCount int `json:"videoCount"`
	ImageCount int `json:"imageCount"`
	NewsCount  int `json:"newsCount"`
}

// MaterialItem represents one permanent material entry.
type MaterialItem struct {
	MediaID   string `json:"mediaId"`
	Name      string `json:"name,omitempty"`
	URL       string `json:"url,omitempty"`
	UpdatedAt int64  `json:"updatedAt,omitempty"`
}

// MaterialListResult is the paginated output of MaterialList.
type MaterialListResult struct {
	Type       string         `json:"type"`
	Items      []MaterialItem `json:"items"`
	Offset     int            `json:"offset"`
	Count      int            `json:"count"`
	Total      int            `json:"total"`
	NextOffset *int           `json:"nextOffset"`
}

// MaterialUploadResult reports an uploaded permanent material.
type MaterialUploadResult struct {
	Type    string `json:"type"`
	MediaID string `json:"mediaId"`
	URL     string `json:"url,omitempty"`
}

// UploadBodyImageResult reports an uploaded inline article image URL.
type UploadBodyImageResult struct {
	URL string `json:"url"`
}

// MaterialDeleteResult reports a deleted permanent material.
type MaterialDeleteResult struct {
	MediaID string `json:"mediaId"`
	Deleted bool   `json:"deleted"`
}

// MaterialCount calls /cgi-bin/material/get_materialcount.
func (c *Client) MaterialCount(ctx context.Context) (*MaterialCountResult, error) {
	res, err := c.callJSON(ctx, "/cgi-bin/material/get_materialcount", nil, nil)
	if err != nil {
		return nil, err
	}
	return &MaterialCountResult{
		VoiceCount: int(floatOr(res["voice_count"], 0)),
		VideoCount: int(floatOr(res["video_count"], 0)),
		ImageCount: int(floatOr(res["image_count"], 0)),
		NewsCount:  int(floatOr(res["news_count"], 0)),
	}, nil
}

// MaterialList calls /cgi-bin/material/batchget_material.
func (c *Client) MaterialList(ctx context.Context, mediaType string, offset, count int) (*MaterialListResult, error) {
	if !validMaterialTypes[mediaType] {
		return nil, newErr("INVALID_TYPE", "素材类型必须为 image、voice、video 或 news。", boolPtr(true))
	}
	if offset < 0 || count < 1 || count > 20 {
		return nil, newErr("INVALID_PAGINATION", "offset 须为非负整数，count 须为 1 到 20 的整数。", boolPtr(true))
	}
	res, err := c.callJSON(ctx, "/cgi-bin/material/batchget_material", map[string]any{
		"type":   mediaType,
		"offset": offset,
		"count":  count,
	}, nil)
	if err != nil {
		return nil, err
	}
	rawItems, _ := res["item"].([]any)
	consumed := int(floatOr(res["item_count"], float64(len(rawItems))))
	total := int(floatOr(res["total_count"], float64(offset+consumed)))

	items := make([]MaterialItem, 0, len(rawItems))
	for _, entry := range rawItems {
		m, _ := entry.(map[string]any)
		items = append(items, MaterialItem{
			MediaID:   strOr(m["media_id"]),
			Name:      strOr(m["name"]),
			URL:       strOr(m["url"]),
			UpdatedAt: int64(floatOr(m["update_time"], 0)),
		})
	}
	var nextOffset *int
	if consumed > 0 && offset+consumed < total {
		n := offset + consumed
		nextOffset = &n
	}
	return &MaterialListResult{
		Type:       mediaType,
		Items:      items,
		Offset:     offset,
		Count:      count,
		Total:      total,
		NextOffset: nextOffset,
	}, nil
}

// MaterialUpload uploads a permanent image/thumb material via /cgi-bin/material/add_material.
func (c *Client) MaterialUpload(ctx context.Context, mediaType, filePath string) (*MaterialUploadResult, error) {
	if mediaType == "" {
		mediaType = "image"
	}
	if mediaType != "image" && mediaType != "thumb" {
		return nil, newErr("INVALID_TYPE", "目前素材上传支持 image 或 thumb 类型。", boolPtr(true))
	}
	img, err := readImageFile(filePath, "", coverLimit, false)
	if err != nil {
		return nil, err
	}
	res, err := c.uploadMedia(ctx, "/cgi-bin/material/add_material", img.name, img.mimeType, img.data, url.Values{"type": []string{mediaType}})
	if err != nil {
		return nil, err
	}
	mid := strOr(res["media_id"])
	if mid == "" {
		return nil, newErr("WECHAT_RESPONSE", "微信未返回素材 media_id。", boolPtr(true))
	}
	return &MaterialUploadResult{
		Type:    mediaType,
		MediaID: mid,
		URL:     strOr(res["url"]),
	}, nil
}

// UploadBodyImage uploads an inline article image (JPG/PNG <= 1 MiB) via /cgi-bin/media/uploadimg.
func (c *Client) UploadBodyImage(ctx context.Context, filePath string) (*UploadBodyImageResult, error) {
	img, err := readImageFile(filePath, "", bodyImageLimit, true)
	if err != nil {
		return nil, err
	}
	res, err := c.uploadMedia(ctx, "/cgi-bin/media/uploadimg", img.name, img.mimeType, img.data, nil)
	if err != nil {
		return nil, err
	}
	u := strOr(res["url"])
	if u == "" || !IsWeixinImage(u) {
		return nil, newErr("WECHAT_RESPONSE", "微信未返回有效的正文图片地址。", boolPtr(true))
	}
	if strings.HasPrefix(strings.ToLower(u), "http://") {
		u = "https://" + u[7:]
	}
	return &UploadBodyImageResult{URL: u}, nil
}

// MaterialDelete removes a permanent material via /cgi-bin/material/del_material.
func (c *Client) MaterialDelete(ctx context.Context, mediaID string) (*MaterialDeleteResult, error) {
	if strings.TrimSpace(mediaID) == "" {
		return nil, newErr("INVALID_TARGET", "删除素材需要提供 media_id。", boolPtr(true))
	}
	if err := c.deleteWithReceipt(ctx, "/cgi-bin/material/del_material", mediaID, map[string]any{"media_id": mediaID}); err != nil {
		return nil, err
	}
	return &MaterialDeleteResult{MediaID: mediaID, Deleted: true}, nil
}
