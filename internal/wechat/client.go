package wechat

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/PuerkitoBio/goquery"
)

const (
	DefaultAPIBase = "https://api.weixin.qq.com"
	bodyImageLimit = 1024 * 1024
	coverLimit     = 10 * 1024 * 1024
)

var (
	tokenErrors = map[string]bool{"40001": true, "40014": true, "42001": true}
	errorHints  = map[string]string{
		"40007": "确认草稿或封面素材属于当前公众号。",
		"40125": "检查公众号 AppSecret。",
		"40164": "将调用机器的公网出口 IP 加入公众号 API 白名单，或配置 WECHAT_TOKEN_URL / WECHAT_HTTP_PROXY 走固定出口。",
		"48001": "当前公众号未获此接口授权，请核对公众号接口权限。",
	}
	imageMIME = map[string]string{
		".jpg":  "image/jpeg",
		".jpeg": "image/jpeg",
		".png":  "image/png",
		".gif":  "image/gif",
		".bmp":  "image/bmp",
	}
	bodyImageExts = map[string]bool{".jpg": true, ".jpeg": true, ".png": true}
	reDataImage   = regexp.MustCompile(`(?i)^data:(image/(?:png|jpeg));base64,([a-z0-9+/]+={0,2})$`)
	reWeixinHosts = map[string]bool{
		"mmbiz.qpic.cn":       true,
		"mmbiz.qlogo.cn":      true,
		"mmbiz.qcloudimg.com": true,
	}
)

// APIError represents an error from the WeChat API or pre-flight validation.
type APIError struct {
	Code           string
	Message        string
	DraftUnchanged *bool
}

func (e *APIError) Error() string { return e.Message }

func boolPtr(v bool) *bool { return &v }

func newErr(code, msg string, unchanged *bool) *APIError {
	return &APIError{Code: code, Message: msg, DraftUnchanged: unchanged}
}

// Config configures the WeChat API client, including fixed-egress proxy options.
type Config struct {
	AppID      string
	AppSecret  string
	APIBase    string // WECHAT_API_BASE (default https://api.weixin.qq.com)
	TokenURL   string // WECHAT_TOKEN_URL (optional relay URL for /cgi-bin/stable_token only)
	ProxyToken string // WECHAT_PROXY_TOKEN (sent as X-Proxy-Token only to custom TokenURL / APIBase)
	HTTPProxy  string // WECHAT_HTTP_PROXY (overrides standard HTTPS_PROXY/HTTP_PROXY)
	HTTPClient *http.Client
}

// ConfigFromEnv builds Config from the process environment.
func ConfigFromEnv() Config {
	return ConfigFromLookup(os.Getenv)
}

// ConfigFromLookup builds Config using the supplied environment-value lookup.
func ConfigFromLookup(lookup func(string) string) Config {
	return Config{
		AppID:      strings.TrimSpace(lookup("WECHAT_APP_ID")),
		AppSecret:  strings.TrimSpace(lookup("WECHAT_APP_SECRET")),
		APIBase:    strings.TrimSpace(lookup("WECHAT_API_BASE")),
		TokenURL:   strings.TrimSpace(lookup("WECHAT_TOKEN_URL")),
		ProxyToken: strings.TrimSpace(lookup("WECHAT_PROXY_TOKEN")),
		HTTPProxy:  strings.TrimSpace(lookup("WECHAT_HTTP_PROXY")),
	}
}

// Client talks to the WeChat Official Account Draft Box API.
type Client struct {
	appID      string
	appSecret  string
	apiBase    string
	tokenURL   string
	proxyToken string
	httpClient *http.Client

	mu             sync.Mutex
	accessToken    string
	tokenExpiresAt time.Time
}

// NewClient creates a WeChat API client.
func NewClient(cfg Config) (*Client, error) {
	base := strings.TrimRight(cfg.APIBase, "/")
	if base == "" {
		base = DefaultAPIBase
	}
	if _, err := url.ParseRequestURI(base); err != nil {
		return nil, newErr("INVALID_CONFIG", "WECHAT_API_BASE 不是有效的 URL。", boolPtr(true))
	}
	if cfg.TokenURL != "" {
		if _, err := url.ParseRequestURI(cfg.TokenURL); err != nil {
			return nil, newErr("INVALID_CONFIG", "WECHAT_TOKEN_URL 不是有效的 URL。", boolPtr(true))
		}
	}

	httpClient := cfg.HTTPClient
	if httpClient == nil {
		tr := http.DefaultTransport.(*http.Transport).Clone()
		if cfg.HTTPProxy != "" {
			pu, err := url.Parse(cfg.HTTPProxy)
			if err != nil {
				return nil, newErr("INVALID_CONFIG", "WECHAT_HTTP_PROXY 不是有效的代理地址。", boolPtr(true))
			}
			tr.Proxy = http.ProxyURL(pu)
		} else {
			tr.Proxy = http.ProxyFromEnvironment
		}
		httpClient = &http.Client{
			Transport: tr,
			Timeout:   30 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}

	return &Client{
		appID:      strings.TrimSpace(cfg.AppID),
		appSecret:  strings.TrimSpace(cfg.AppSecret),
		apiBase:    base,
		tokenURL:   strings.TrimSpace(cfg.TokenURL),
		proxyToken: strings.TrimSpace(cfg.ProxyToken),
		httpClient: httpClient,
	}, nil
}

// DraftSummary is a single article entry returned by List.
type DraftSummary struct {
	ID        string `json:"id"`
	Index     int    `json:"index"`
	Title     string `json:"title"`
	Author    string `json:"author,omitempty"`
	Digest    string `json:"digest,omitempty"`
	UpdatedAt int64  `json:"updatedAt,omitempty"`
}

// ListResult is the paginated output of List.
type ListResult struct {
	Items      []DraftSummary `json:"items"`
	Offset     int            `json:"offset"`
	Count      int            `json:"count"`
	Total      int            `json:"total"`
	NextOffset *int           `json:"nextOffset"`
}

// Article represents a WeChat draft article (used for Get, Create, Update).
type Article struct {
	ID                 string         `json:"id,omitempty"`
	Index              int            `json:"index"`
	UpdatedAt          int64          `json:"updatedAt,omitempty"`
	ArticleType        string         `json:"articleType,omitempty"`
	Title              string         `json:"title"`
	HTML               string         `json:"html"`
	Author             string         `json:"author,omitempty"`
	Digest             string         `json:"digest,omitempty"`
	ContentSourceURL   string         `json:"contentSourceUrl,omitempty"`
	ThumbMediaID       string         `json:"thumbMediaId,omitempty"`
	CoverURL           string         `json:"coverUrl,omitempty"`
	NeedOpenComment    *int           `json:"needOpenComment,omitempty"`
	OnlyFansCanComment *int           `json:"onlyFansCanComment,omitempty"`
	CoverInfo          map[string]any `json:"coverInfo,omitempty"`
	ProductInfo        map[string]any `json:"productInfo,omitempty"`
	ImageInfo          map[string]any `json:"imageInfo,omitempty"`

	// Local-only fields (not serialized in draft payloads).
	CoverPath  string `json:"coverPath,omitempty"`
	AssetsRoot string `json:"-"`
}

// DraftRef identifies a draft article by media_id and index.
type DraftRef struct {
	ID    string `json:"id"`
	Index int    `json:"index"`
}

// DeleteResult reports a verified draft deletion.
type DeleteResult struct {
	ID           string `json:"id"`
	Deleted      bool   `json:"deleted"`
	Title        string `json:"title"`
	ArticleCount int    `json:"articleCount"`
}

// IsWeixinImage checks whether a URL points to an official WeChat image CDN host.
func IsWeixinImage(source string) bool {
	s := strings.TrimSpace(source)
	if strings.HasPrefix(s, "//") {
		s = "https:" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	if u.User != nil {
		return false
	}
	return reWeixinHosts[strings.ToLower(u.Hostname())]
}

func validateTarget(id string, index int) error {
	if strings.TrimSpace(id) == "" || index < 0 {
		return newErr("INVALID_TARGET", "草稿需要有效 ID 和从 0 开始的篇内序号。", boolPtr(true))
	}
	return nil
}

func (c *Client) isOfficialHost(rawURL string) bool {
	u, err := url.Parse(rawURL)
	return err == nil && strings.EqualFold(u.Hostname(), "api.weixin.qq.com")
}

func (c *Client) request(ctx context.Context, fullURL string, pathForErr string, query url.Values, body io.Reader, contentType string) (map[string]any, error) {
	var ambiguousWrite *bool
	switch pathForErr {
	case "/cgi-bin/draft/add", "/cgi-bin/draft/update", "/cgi-bin/draft/delete",
		"/cgi-bin/material/del_material", "/cgi-bin/freepublish/delete":
		ambiguousWrite = boolPtr(false)
	}

	u, err := url.Parse(fullURL)
	if err != nil {
		return nil, newErr("INVALID_URL", fmt.Sprintf("无效接口地址：%s", pathForErr), boolPtr(true))
	}
	if len(query) > 0 {
		q := u.Query()
		for k, vs := range query {
			for _, v := range vs {
				q.Set(k, v)
			}
		}
		u.RawQuery = q.Encode()
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), body)
	if err != nil {
		return nil, newErr("WECHAT_NETWORK", fmt.Sprintf("构建微信接口 %s 请求失败。", pathForErr), boolPtr(true))
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if c.proxyToken != "" && !c.isOfficialHost(u.String()) {
		req.Header.Set("X-Proxy-Token", c.proxyToken)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		// Transport errors can include the request URL and proxy credentials.
		return nil, newErr("WECHAT_NETWORK", fmt.Sprintf("微信接口 %s 网络请求失败。", pathForErr), ambiguousWrite)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, newErr("WECHAT_HTTP", fmt.Sprintf("微信接口 %s 返回 HTTP %d。", pathForErr, resp.StatusCode), ambiguousWrite)
	}

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, newErr("WECHAT_NETWORK", fmt.Sprintf("读取微信接口 %s 响应失败。", pathForErr), ambiguousWrite)
	}
	var result map[string]any
	if err := json.Unmarshal(raw, &result); err != nil || result == nil {
		return nil, newErr("WECHAT_RESPONSE", fmt.Sprintf("微信接口 %s 未返回有效 JSON。", pathForErr), ambiguousWrite)
	}

	if _, present := result["errcode"]; present {
		code, err := apiResponseCode(raw)
		if err != nil {
			return nil, newErr("WECHAT_RESPONSE", fmt.Sprintf("微信接口 %s 返回无效的 errcode。", pathForErr), ambiguousWrite)
		}
		if code != 0 {
			codeText := strconv.FormatInt(code, 10)
			// Provider messages can contain arbitrary URLs and credentials.
			msg := fmt.Sprintf("微信接口 %s 返回错误码 %s。", pathForErr, codeText)
			return nil, newErr(codeText, msg+errorHints[codeText], boolPtr(true))
		}
	}
	return result, nil
}

func apiResponseCode(raw []byte) (int64, error) {
	// Read the code before converting it to float64, which can round a
	// fractional value to zero and make an invalid receipt look successful.
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return 0, err
	}
	var code json.Number
	if err := json.Unmarshal(fields["errcode"], &code); err != nil {
		return 0, err
	}
	return code.Int64()
}

func (c *Client) token(ctx context.Context) (string, error) {
	if c.appID == "" || c.appSecret == "" {
		return "", newErr("WECHAT_CREDENTIALS", "请配置 WECHAT_APP_ID 和 WECHAT_APP_SECRET。", boolPtr(true))
	}
	c.mu.Lock()
	if c.accessToken != "" && time.Now().Before(c.tokenExpiresAt) {
		tok := c.accessToken
		c.mu.Unlock()
		return tok, nil
	}
	c.mu.Unlock()

	payload, _ := json.Marshal(map[string]any{
		"grant_type":    "client_credential",
		"appid":         c.appID,
		"secret":        c.appSecret,
		"force_refresh": false,
	})
	endpoint := c.apiBase + "/cgi-bin/stable_token"
	if c.tokenURL != "" {
		endpoint = c.tokenURL
	}
	res, err := c.request(ctx, endpoint, "/cgi-bin/stable_token", nil, bytes.NewReader(payload), "application/json")
	if err != nil {
		return "", err
	}
	tok, _ := res["access_token"].(string)
	if tok == "" {
		return "", newErr("WECHAT_RESPONSE", "微信未返回 access_token。", boolPtr(true))
	}
	lifetime := 7200.0
	if exp, ok := res["expires_in"].(float64); ok && exp > 0 {
		lifetime = exp
	}
	c.mu.Lock()
	c.accessToken = tok
	c.tokenExpiresAt = time.Now().Add(time.Duration(max(0, lifetime-60)) * time.Second)
	c.mu.Unlock()
	return tok, nil
}

func (c *Client) callJSON(ctx context.Context, apiPath string, body any, extraQuery url.Values) (map[string]any, error) {
	var raw []byte
	if body != nil {
		var err error
		raw, err = json.Marshal(body)
		if err != nil {
			return nil, err
		}
	}
	send := func(tok string) (map[string]any, error) {
		q := url.Values{}
		for k, vs := range extraQuery {
			q[k] = vs
		}
		q.Set("access_token", tok)
		var r io.Reader
		ct := ""
		if raw != nil {
			r = bytes.NewReader(raw)
			ct = "application/json"
		}
		return c.request(ctx, c.apiBase+apiPath, apiPath, q, r, ct)
	}

	tok, err := c.token(ctx)
	if err != nil {
		return nil, err
	}
	res, err := send(tok)
	var apiErr *APIError
	if err != nil && errors.As(err, &apiErr) && tokenErrors[apiErr.Code] {
		c.mu.Lock()
		if c.accessToken == tok {
			c.tokenExpiresAt = time.Time{}
		}
		c.mu.Unlock()
		tok, err = c.token(ctx)
		if err != nil {
			return nil, err
		}
		return send(tok)
	}
	return res, err
}

func (c *Client) deleteWithReceipt(ctx context.Context, apiPath, target string, body any) error {
	res, err := c.callJSON(ctx, apiPath, body, nil)
	if err == nil {
		if _, present := res["errcode"]; present {
			return nil
		}
		err = newErr("WECHAT_RESPONSE", "微信未返回删除回执。", boolPtr(false))
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.DraftUnchanged != nil && !*apiErr.DraftUnchanged {
		msg := fmt.Sprintf("删除目标 %q 的结果未知。%s 请核实后再试。", target, err)
		return newErr("DELETE_OUTCOME_UNKNOWN", msg, boolPtr(false))
	}
	return err
}

func (c *Client) uploadMedia(ctx context.Context, apiPath string, name, mimeType string, data []byte, extraQuery url.Values) (map[string]any, error) {
	buildBody := func() (io.Reader, string, error) {
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		h := make(textproto.MIMEHeader)
		h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="media"; filename="%s"`, strings.ReplaceAll(name, `"`, "")))
		h.Set("Content-Type", mimeType)
		part, err := w.CreatePart(h)
		if err != nil {
			return nil, "", err
		}
		if _, err := part.Write(data); err != nil {
			return nil, "", err
		}
		if err := w.Close(); err != nil {
			return nil, "", err
		}
		return &buf, w.FormDataContentType(), nil
	}

	send := func(tok string) (map[string]any, error) {
		r, ct, err := buildBody()
		if err != nil {
			return nil, err
		}
		q := url.Values{}
		for k, vs := range extraQuery {
			q[k] = vs
		}
		q.Set("access_token", tok)
		return c.request(ctx, c.apiBase+apiPath, apiPath, q, r, ct)
	}

	tok, err := c.token(ctx)
	if err != nil {
		return nil, err
	}
	res, err := send(tok)
	var apiErr *APIError
	if err != nil && errors.As(err, &apiErr) && tokenErrors[apiErr.Code] {
		c.mu.Lock()
		if c.accessToken == tok {
			c.tokenExpiresAt = time.Time{}
		}
		c.mu.Unlock()
		tok, err = c.token(ctx)
		if err != nil {
			return nil, err
		}
		return send(tok)
	}
	return res, err
}

// List returns a page of drafts from WeChat.
func (c *Client) List(ctx context.Context, offset, count int) (*ListResult, error) {
	if offset < 0 || count < 1 || count > 20 {
		return nil, newErr("INVALID_PAGINATION", "offset 须为非负整数，count 须为 1 到 20 的整数。", boolPtr(true))
	}
	res, err := c.callJSON(ctx, "/cgi-bin/draft/batchget", map[string]any{
		"offset": offset, "count": count, "no_content": 0,
	}, nil)
	if err != nil {
		return nil, err
	}
	rawItems, _ := res["item"].([]any)
	consumed := int(floatOr(res["item_count"], float64(len(rawItems))))
	total := int(floatOr(res["total_count"], float64(offset+consumed)))

	items := make([]DraftSummary, 0, len(rawItems))
	for _, entry := range rawItems {
		draft, _ := entry.(map[string]any)
		mediaID, _ := draft["media_id"].(string)
		updatedAt := int64(floatOr(draft["update_time"], 0))
		content, _ := draft["content"].(map[string]any)
		newsItems, _ := content["news_item"].([]any)
		for idx, rawArt := range newsItems {
			art, _ := rawArt.(map[string]any)
			items = append(items, DraftSummary{
				ID:        mediaID,
				Index:     idx,
				Title:     strOr(art["title"]),
				Author:    strOr(art["author"]),
				Digest:    strOr(art["digest"]),
				UpdatedAt: updatedAt,
			})
		}
	}
	var nextOffset *int
	if consumed > 0 && offset+consumed < total {
		n := offset + consumed
		nextOffset = &n
	}
	return &ListResult{
		Items:      items,
		Offset:     offset,
		Count:      count,
		Total:      total,
		NextOffset: nextOffset,
	}, nil
}

// Get retrieves a single draft article.
func (c *Client) Get(ctx context.Context, id string, index int) (*Article, error) {
	if err := validateTarget(id, index); err != nil {
		return nil, err
	}
	res, err := c.callJSON(ctx, "/cgi-bin/draft/get", map[string]any{"media_id": id}, nil)
	if err != nil {
		return nil, err
	}
	newsItems := extractNewsItems(res)
	if index >= len(newsItems) {
		return nil, newErr("DRAFT_NOT_FOUND", "未找到指定篇内序号的草稿。", boolPtr(true))
	}
	artMap, _ := newsItems[index].(map[string]any)
	return normalizeArticle(artMap, id, index, int64(floatOr(res["update_time"], 0))), nil
}

func extractNewsItems(res map[string]any) []any {
	if items, ok := res["news_item"].([]any); ok {
		return items
	}
	if content, ok := res["content"].(map[string]any); ok {
		if items, ok := content["news_item"].([]any); ok {
			return items
		}
	}
	return nil
}

func normalizeArticle(raw map[string]any, id string, index int, updatedAt int64) *Article {
	a := &Article{
		ID:               id,
		Index:            index,
		UpdatedAt:        updatedAt,
		ArticleType:      strOr(raw["article_type"]),
		Title:            strOr(raw["title"]),
		HTML:             strOr(raw["content"]),
		Author:           strOr(raw["author"]),
		Digest:           strOr(raw["digest"]),
		ContentSourceURL: strOr(raw["content_source_url"]),
		ThumbMediaID:     strOr(raw["thumb_media_id"]),
		CoverURL:         strOr(raw["thumb_url"]),
	}
	if a.ArticleType == "" {
		a.ArticleType = "news"
	}
	if v, ok := raw["need_open_comment"].(float64); ok {
		n := int(v)
		a.NeedOpenComment = &n
	}
	if v, ok := raw["only_fans_can_comment"].(float64); ok {
		n := int(v)
		a.OnlyFansCanComment = &n
	}
	if m, ok := raw["cover_info"].(map[string]any); ok {
		a.CoverInfo = m
	}
	if m, ok := raw["product_info"].(map[string]any); ok {
		a.ProductInfo = m
	}
	if m, ok := raw["image_info"].(map[string]any); ok {
		a.ImageInfo = m
	}
	return a
}

type loadedImage struct {
	name     string
	mimeType string
	data     []byte
}

func readImageFile(imgPath, root string, maxBytes int64, bodyOnly bool) (*loadedImage, error) {
	actual, err := filepath.EvalSymlinks(imgPath)
	if err != nil {
		return nil, newErr("IMAGE_FILE", fmt.Sprintf("图片文件不存在：%s", imgPath), boolPtr(true))
	}
	if root != "" {
		actualRoot, err := filepath.EvalSymlinks(root)
		if err != nil {
			return nil, newErr("IMAGE_SOURCE", "文章素材目录无效。", boolPtr(true))
		}
		rel, err := filepath.Rel(actualRoot, actual)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			return nil, newErr("IMAGE_SOURCE", "图片文件须位于文章目录中。", boolPtr(true))
		}
	}
	ext := strings.ToLower(filepath.Ext(actual))
	if bodyOnly && !bodyImageExts[ext] {
		return nil, newErr("IMAGE_FILE", "微信 API 的正文图片只接受 JPG 或 PNG，请先转换图片格式。", boolPtr(true))
	}
	mimeType, ok := imageMIME[ext]
	if !ok {
		return nil, newErr("IMAGE_FILE", "图片格式不支持上传。", boolPtr(true))
	}
	info, err := os.Stat(actual)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || info.Size() > maxBytes {
		return nil, newErr("IMAGE_FILE", "图片格式或大小不符合上传要求。", boolPtr(true))
	}
	data, err := os.ReadFile(actual)
	if err != nil {
		return nil, newErr("IMAGE_FILE", "读取图片文件失败。", boolPtr(true))
	}
	return &loadedImage{name: filepath.Base(actual), mimeType: mimeType, data: data}, nil
}

func loadBodyImage(source, root string) (*loadedImage, error) {
	if strings.HasPrefix(strings.ToLower(source), "data:") {
		m := reDataImage.FindStringSubmatch(source)
		if m == nil {
			return nil, newErr("IMAGE_SOURCE", "微信 API 的内嵌正文图片须为 1 MiB 内的 JPG 或 PNG。", boolPtr(true))
		}
		data, err := base64.StdEncoding.DecodeString(m[2])
		if err != nil || len(data) == 0 || len(data) > bodyImageLimit {
			return nil, newErr("IMAGE_SOURCE", "微信 API 的内嵌正文图片须为 1 MiB 内的 JPG 或 PNG。", boolPtr(true))
		}
		mt := strings.ToLower(m[1])
		ext := strings.Split(mt, "/")[1]
		return &loadedImage{name: "inline." + ext, mimeType: mt, data: data}, nil
	}
	imgPath := source
	if strings.HasPrefix(strings.ToLower(source), "file:") {
		u, err := url.Parse(source)
		if err != nil {
			return nil, newErr("IMAGE_SOURCE", "正文图片的 file URL 无效。", boolPtr(true))
		}
		imgPath = u.Path
	} else if !filepath.IsAbs(source) || strings.HasPrefix(source, "//") {
		return nil, newErr("IMAGE_SOURCE", "正文图片须使用本地文件或已有的微信 CDN 地址。", boolPtr(true))
	}
	return readImageFile(imgPath, root, bodyImageLimit, true)
}

func (c *Client) preparePayload(ctx context.Context, input *Article, current *Article) (map[string]any, error) {
	if (current != nil && current.ArticleType != "" && current.ArticleType != "news") ||
		(input.ArticleType != "" && input.ArticleType != "news") {
		return nil, newErr("UNSUPPORTED_ARTICLE", "此工具支持图文文章草稿，当前草稿为图片消息。", boolPtr(true))
	}

	merged := Article{ArticleType: "news"}
	if current != nil {
		merged = *current
	}
	if input.Title != "" {
		merged.Title = input.Title
	}
	if input.HTML != "" {
		merged.HTML = input.HTML
	}
	if input.Author != "" {
		merged.Author = input.Author
	}
	if input.Digest != "" {
		merged.Digest = input.Digest
	}
	if input.ContentSourceURL != "" {
		merged.ContentSourceURL = input.ContentSourceURL
	}
	if input.ThumbMediaID != "" {
		merged.ThumbMediaID = input.ThumbMediaID
	}
	if input.NeedOpenComment != nil {
		merged.NeedOpenComment = input.NeedOpenComment
	}
	if input.OnlyFansCanComment != nil {
		merged.OnlyFansCanComment = input.OnlyFansCanComment
	}
	if input.CoverInfo != nil {
		merged.CoverInfo = input.CoverInfo
	}
	if input.ProductInfo != nil {
		merged.ProductInfo = input.ProductInfo
	}
	if input.ImageInfo != nil {
		merged.ImageInfo = input.ImageInfo
	}

	if strings.TrimSpace(merged.Title) == "" || strings.TrimSpace(merged.HTML) == "" {
		return nil, newErr("INVALID_ARTICLE", "图文草稿需要标题和 HTML 正文。", boolPtr(true))
	}
	if input.CoverPath == "" && merged.ThumbMediaID == "" && current == nil {
		return nil, newErr("COVER_REQUIRED", "新建图文草稿需要封面图或永久素材 ID。", boolPtr(true))
	}

	// Parse HTML and find all non-WeChat body images.
	doc, err := goquery.NewDocumentFromReader(strings.NewReader("<body>" + merged.HTML + "</body>"))
	if err != nil {
		return nil, newErr("INVALID_ARTICLE", "无法解析文章 HTML。", boolPtr(true))
	}
	type pendingImg struct {
		sel  *goquery.Selection
		attr string
		src  string
	}
	var refs []pendingImg
	loaded := map[string]*loadedImage{}
	var loadErr error
	doc.Find("img").EachWithBreak(func(_ int, sel *goquery.Selection) bool {
		for _, attr := range []string{"src", "data-src"} {
			val, exists := sel.Attr(attr)
			val = strings.TrimSpace(val)
			if !exists || val == "" || IsWeixinImage(val) {
				continue
			}
			if _, seen := loaded[val]; !seen {
				img, err := loadBodyImage(val, input.AssetsRoot)
				if err != nil {
					loadErr = err
					return false
				}
				loaded[val] = img
			}
			refs = append(refs, pendingImg{sel: sel, attr: attr, src: val})
		}
		return true
	})
	if loadErr != nil {
		return nil, loadErr
	}

	// Upload cover if provided.
	if input.CoverPath != "" {
		cover, err := readImageFile(input.CoverPath, input.AssetsRoot, coverLimit, false)
		if err != nil {
			return nil, err
		}
		q := url.Values{"type": []string{"image"}}
		res, err := c.uploadMedia(ctx, "/cgi-bin/material/add_material", cover.name, cover.mimeType, cover.data, q)
		if err != nil {
			return nil, err
		}
		mid := strOr(res["media_id"])
		if mid == "" {
			return nil, newErr("WECHAT_RESPONSE", "微信未返回封面素材 ID。", boolPtr(true))
		}
		merged.ThumbMediaID = mid
		if input.CoverInfo == nil {
			merged.CoverInfo = nil
		}
	}

	// Upload unique body images and replace attributes.
	uploadedURLs := map[string]string{}
	for src, img := range loaded {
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
		uploadedURLs[src] = u
	}
	if len(refs) > 0 {
		for _, r := range refs {
			r.sel.SetAttr(r.attr, uploadedURLs[r.src])
		}
		rendered, err := doc.Find("body").Html()
		if err != nil {
			return nil, err
		}
		merged.HTML = rendered
	}

	payload := map[string]any{
		"article_type": "news",
		"title":        merged.Title,
		"content":      merged.HTML,
	}
	if merged.Author != "" {
		payload["author"] = merged.Author
	}
	if merged.Digest != "" {
		payload["digest"] = merged.Digest
	}
	if merged.ContentSourceURL != "" {
		payload["content_source_url"] = merged.ContentSourceURL
	}
	if merged.ThumbMediaID != "" {
		payload["thumb_media_id"] = merged.ThumbMediaID
	}
	if merged.NeedOpenComment != nil {
		payload["need_open_comment"] = *merged.NeedOpenComment
	}
	if merged.OnlyFansCanComment != nil {
		payload["only_fans_can_comment"] = *merged.OnlyFansCanComment
	}
	if merged.CoverInfo != nil {
		payload["cover_info"] = merged.CoverInfo
	}
	if merged.ProductInfo != nil {
		payload["product_info"] = merged.ProductInfo
	}
	if merged.ImageInfo != nil {
		payload["image_info"] = merged.ImageInfo
	}
	return payload, nil
}

// Create uploads assets and creates a new WeChat draft.
func (c *Client) Create(ctx context.Context, article *Article) (*DraftRef, error) {
	payload, err := c.preparePayload(ctx, article, nil)
	if err != nil {
		return nil, err
	}
	res, err := c.callJSON(ctx, "/cgi-bin/draft/add", map[string]any{"articles": []any{payload}}, nil)
	if err != nil {
		return nil, err
	}
	mid := strOr(res["media_id"])
	if mid == "" {
		return nil, newErr("WECHAT_RESPONSE", "微信未返回新草稿 ID。请查看草稿箱再重试。", boolPtr(false))
	}
	return &DraftRef{ID: mid, Index: 0}, nil
}

// Update updates a single article in an existing draft with remote conflict checks.
func (c *Client) Update(ctx context.Context, ref DraftRef, expected *Article, article *Article) (*DraftRef, error) {
	current, err := c.Get(ctx, ref.ID, ref.Index)
	if err != nil {
		return nil, err
	}
	if expected != nil && !reflect.DeepEqual(expected, current) {
		return nil, newErr("DRAFT_CONFLICT", "微信草稿已变化，请重新读取后再更新。", boolPtr(true))
	}
	payload, err := c.preparePayload(ctx, article, current)
	if err != nil {
		return nil, err
	}
	latest, err := c.Get(ctx, ref.ID, ref.Index)
	if err != nil {
		return nil, err
	}
	if !reflect.DeepEqual(current, latest) {
		return nil, newErr("DRAFT_CONFLICT", "微信草稿已变化，请重新读取后再更新。", boolPtr(true))
	}
	res, err := c.callJSON(ctx, "/cgi-bin/draft/update", map[string]any{
		"media_id": ref.ID,
		"index":    ref.Index,
		"articles": payload,
	}, nil)
	if err != nil {
		return nil, err
	}
	if int(floatOr(res["errcode"], -1)) != 0 {
		return nil, newErr("WECHAT_RESPONSE", "微信未明确确认草稿更新。请查看草稿箱再重试。", boolPtr(false))
	}
	return &DraftRef{ID: ref.ID, Index: ref.Index}, nil
}

// Delete removes a draft after verifying exact first-article title and multi-article guard.
func (c *Client) Delete(ctx context.Context, id, title string, all bool) (*DeleteResult, error) {
	if err := validateTarget(id, 0); err != nil {
		return nil, err
	}
	if strings.TrimSpace(title) == "" {
		return nil, newErr("DELETE_TITLE_REQUIRED", "删除草稿需要提供首篇标题用于防误删核对。", boolPtr(true))
	}
	res, err := c.callJSON(ctx, "/cgi-bin/draft/get", map[string]any{"media_id": id}, nil)
	if err != nil {
		return nil, err
	}
	items := extractNewsItems(res)
	if len(items) == 0 {
		return nil, newErr("DRAFT_NOT_FOUND", "未找到指定草稿。", boolPtr(true))
	}
	first, _ := items[0].(map[string]any)
	actualTitle := strOr(first["title"])
	if actualTitle != title {
		return nil, newErr("DELETE_TITLE_MISMATCH", fmt.Sprintf("标题核对不一致，取消删除。远端标题为「%s」。", actualTitle), boolPtr(true))
	}
	if len(items) > 1 && !all {
		return nil, newErr("MULTI_ARTICLE_DRAFT", fmt.Sprintf("该草稿包含 %d 篇文章，微信 API 删除会移除整组草稿。确认删除整组请传 --all / all: true。", len(items)), boolPtr(true))
	}
	if err := c.deleteWithReceipt(ctx, "/cgi-bin/draft/delete", id, map[string]any{"media_id": id}); err != nil {
		return nil, err
	}
	return &DeleteResult{
		ID:           id,
		Deleted:      true,
		Title:        actualTitle,
		ArticleCount: len(items),
	}, nil
}

func strOr(v any) string {
	s, _ := v.(string)
	return s
}

func floatOr(v any, fallback float64) float64 {
	if f, ok := v.(float64); ok {
		return f
	}
	return fallback
}
