package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/xiayuguo/gzh/internal/article"
	"github.com/xiayuguo/gzh/internal/config"
	"github.com/xiayuguo/gzh/internal/syncer"
	"github.com/xiayuguo/gzh/internal/wechat"
)

const protocolVersion = "2025-03-26"

// Handler abstracts the WeChat API + account identity for MCP tool execution.
type Handler struct {
	ClientFactory  func(profile string) (*wechat.Client, string, error)
	ProfileLister  func() ([]config.PublicProfile, error)
	DefaultProfile string
	Version        string
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type toolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	Annotations map[string]any `json:"annotations,omitempty"`
}

func toolDefinitions() []toolDef {
	ro := map[string]any{"readOnlyHint": true, "destructiveHint": false}
	rw := map[string]any{"readOnlyHint": false, "destructiveHint": false}
	del := map[string]any{"readOnlyHint": false, "destructiveHint": true}

	defs := []toolDef{
		// Account & Diagnostics
		{
			Name:        "profile_list",
			Description: "List configured WeChat Official Account profiles (redacted; never returns secrets).",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
			Annotations: ro,
		},
		{
			Name:        "account_doctor",
			Description: "Probe WeChat Official Account credentials, IP whitelist, and read-only API permissions.",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
			Annotations: ro,
		},
		{
			Name:        "account_quota",
			Description: "Query remaining API call quota for a given WeChat cgi_path (e.g. /cgi-bin/draft/add).",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"path"},
				"properties": map[string]any{
					"path": map[string]any{"type": "string", "minLength": 1},
				},
			},
			Annotations: ro,
		},

		// Drafts
		{
			Name:        "draft_preview",
			Description: "Inspect a local article directory, Markdown file, or standalone HTML file ready for upload.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"dir":    map[string]any{"type": "string", "description": "Local article directory"},
					"md":     map[string]any{"type": "string", "description": "Standalone Markdown file path"},
					"html":   map[string]any{"type": "string", "description": "Standalone HTML file path"},
					"theme":  map[string]any{"type": "string", "enum": []string{"clean", "geek", "warm", "none"}, "description": "Built-in theme for md"},
					"css":    map[string]any{"type": "string", "description": "Optional custom CSS file path for md"},
					"cover":  map[string]any{"type": "string"},
					"title":  map[string]any{"type": "string"},
					"author": map[string]any{"type": "string"},
					"digest": map[string]any{"type": "string"},
				},
			},
			Annotations: ro,
		},
		{
			Name:        "draft_list",
			Description: "List drafts from WeChat Official Account. Optional query filters the requested page.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"offset": map[string]any{"type": "integer", "minimum": 0, "default": 0},
					"count":  map[string]any{"type": "integer", "minimum": 1, "maximum": 20, "default": 20},
					"query":  map[string]any{"type": "string"},
				},
			},
			Annotations: ro,
		},
		{
			Name:        "draft_get",
			Description: "Read an existing article in a WeChat draft by media_id and index.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"id"},
				"properties": map[string]any{
					"id":    map[string]any{"type": "string", "minLength": 1},
					"index": map[string]any{"type": "integer", "minimum": 0, "default": 0},
				},
			},
			Annotations: ro,
		},
		{
			Name:        "draft_pull",
			Description: "Download a WeChat draft into a brand-new local directory with .wechat-draft.json state.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"id", "dir"},
				"properties": map[string]any{
					"id":    map[string]any{"type": "string", "minLength": 1},
					"index": map[string]any{"type": "integer", "minimum": 0, "default": 0},
					"dir":   map[string]any{"type": "string", "minLength": 1},
				},
			},
			Annotations: rw,
		},
		{
			Name:        "draft_push",
			Description: "Save local directory, Markdown (--md with built-in WeChat themes), or HTML to WeChat drafts.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"dir":    map[string]any{"type": "string"},
					"md":     map[string]any{"type": "string"},
					"html":   map[string]any{"type": "string"},
					"theme":  map[string]any{"type": "string", "enum": []string{"clean", "geek", "warm", "none"}},
					"css":    map[string]any{"type": "string"},
					"cover":  map[string]any{"type": "string"},
					"title":  map[string]any{"type": "string"},
					"author": map[string]any{"type": "string"},
					"digest": map[string]any{"type": "string"},
					"id":     map[string]any{"type": "string"},
					"index":  map[string]any{"type": "integer", "minimum": 0, "default": 0},
				},
			},
			Annotations: rw,
		},
		{
			Name:        "draft_delete",
			Description: "Permanently delete a WeChat draft after exact first-article title verification.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"id", "title"},
				"properties": map[string]any{
					"id":    map[string]any{"type": "string", "minLength": 1},
					"title": map[string]any{"type": "string", "minLength": 1},
					"all":   map[string]any{"type": "boolean"},
				},
			},
			Annotations: del,
		},

		// Materials
		{
			Name:        "material_count",
			Description: "Get total counts of permanent materials (image, voice, video, news).",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
			Annotations: ro,
		},
		{
			Name:        "material_list",
			Description: "List permanent materials by type (image, voice, video, news).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"type":   map[string]any{"type": "string", "enum": []string{"image", "voice", "video", "news"}, "default": "image"},
					"offset": map[string]any{"type": "integer", "minimum": 0, "default": 0},
					"count":  map[string]any{"type": "integer", "minimum": 1, "maximum": 20, "default": 20},
				},
			},
			Annotations: ro,
		},
		{
			Name:        "material_upload",
			Description: "Upload a permanent image/thumb material or inline article image (bodyImage=true).",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"file"},
				"properties": map[string]any{
					"file":      map[string]any{"type": "string", "minLength": 1},
					"type":      map[string]any{"type": "string", "enum": []string{"image", "thumb"}, "default": "image"},
					"bodyImage": map[string]any{"type": "boolean", "description": "If true, uses media/uploadimg and returns mmbiz.qpic.cn URL"},
				},
			},
			Annotations: rw,
		},
		{
			Name:        "material_delete",
			Description: "Delete a permanent material by media_id.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"id"},
				"properties": map[string]any{
					"id": map[string]any{"type": "string", "minLength": 1},
				},
			},
			Annotations: del,
		},

		// Published articles
		{
			Name:        "publish_list",
			Description: "List published articles (freepublish/batchget).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"offset":    map[string]any{"type": "integer", "minimum": 0, "default": 0},
					"count":     map[string]any{"type": "integer", "minimum": 1, "maximum": 20, "default": 20},
					"noContent": map[string]any{"type": "boolean", "default": true},
				},
			},
			Annotations: ro,
		},
		{
			Name:        "publish_get",
			Description: "Get a published article by article_id (freepublish/getarticle).",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"id"},
				"properties": map[string]any{
					"id": map[string]any{"type": "string", "minLength": 1},
				},
			},
			Annotations: ro,
		},
		{
			Name:        "publish_submit",
			Description: "Submit an existing draft media_id for publishing (freepublish/submit).",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"id"},
				"properties": map[string]any{
					"id": map[string]any{"type": "string", "minLength": 1},
				},
			},
			Annotations: rw,
		},
		{
			Name:        "publish_status",
			Description: "Check publish task status by publish_id (freepublish/get).",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"id"},
				"properties": map[string]any{
					"id": map[string]any{"type": "string", "minLength": 1},
				},
			},
			Annotations: ro,
		},
		{
			Name:        "publish_delete",
			Description: "Delete one published article by its 0-based index from publish_list, or the entire record with all=true. Exactly one of index/all is required.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"id"},
				"properties": map[string]any{
					"id":    map[string]any{"type": "string", "minLength": 1},
					"index": map[string]any{"type": "integer", "minimum": 0},
					"all":   map[string]any{"type": "boolean"},
				},
			},
			Annotations: del,
		},

		// Stats (datacube)
		{
			Name:        "stats_query",
			Description: "Query WeChat datacube analytics (user-summary, user-cumulate, article-summary, article-total, user-read, user-share).",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"metric", "begin", "end"},
				"properties": map[string]any{
					"metric": map[string]any{"type": "string", "enum": []string{"user-summary", "user-cumulate", "article-summary", "article-total", "user-read", "user-share"}},
					"begin":  map[string]any{"type": "string", "description": "YYYY-MM-DD"},
					"end":    map[string]any{"type": "string", "description": "YYYY-MM-DD"},
				},
			},
			Annotations: ro,
		},

		// Comments
		{
			Name:        "comment_list",
			Description: "List comments on a published article by msg_data_id.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"msgId"},
				"properties": map[string]any{
					"msgId": map[string]any{"type": "integer", "minimum": 1},
					"index": map[string]any{"type": "integer", "minimum": 0, "default": 0},
					"begin": map[string]any{"type": "integer", "minimum": 0, "default": 0},
					"count": map[string]any{"type": "integer", "minimum": 1, "maximum": 50, "default": 20},
					"type":  map[string]any{"type": "integer", "minimum": 0, "maximum": 2, "default": 0},
				},
			},
			Annotations: ro,
		},
		{
			Name:        "comment_manage",
			Description: "Reply to, elect/unelect, or delete a comment on a published article.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"action", "msgId", "commentId"},
				"properties": map[string]any{
					"action":    map[string]any{"type": "string", "enum": []string{"reply", "markelect", "unmarkelect", "delete", "delete-reply"}},
					"msgId":     map[string]any{"type": "integer", "minimum": 1},
					"index":     map[string]any{"type": "integer", "minimum": 0, "default": 0},
					"commentId": map[string]any{"type": "integer", "minimum": 1},
					"content":   map[string]any{"type": "string", "description": "Required when action is reply"},
				},
			},
			Annotations: rw,
		},
	}
	// Inject optional `profile` parameter into every WeChat API tool.
	for i := range defs {
		if defs[i].Name == "profile_list" || defs[i].Name == "draft_preview" {
			continue
		}
		props, _ := defs[i].InputSchema["properties"].(map[string]any)
		if props != nil {
			props["profile"] = map[string]any{
				"type":        "string",
				"description": "Optional account profile name from profile_list",
			}
		}
	}
	return defs
}

// ServeStdio runs a line-delimited JSON-RPC 2.0 MCP server on in/out.
func (h *Handler) ServeStdio(ctx context.Context, in io.Reader, out io.Writer) error {
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	enc := json.NewEncoder(out)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req rpcRequest
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			_ = enc.Encode(rpcResponse{
				JSONRPC: "2.0",
				ID:      json.RawMessage("null"),
				Error:   &rpcError{Code: -32700, Message: "parse error"},
			})
			continue
		}
		if len(req.ID) == 0 || string(req.ID) == "null" {
			continue
		}
		resp := h.handle(ctx, &req)
		if err := enc.Encode(resp); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func (h *Handler) handle(ctx context.Context, req *rpcRequest) rpcResponse {
	ver := h.Version
	if ver == "" {
		ver = "0.1.0"
	}
	switch req.Method {
	case "initialize":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": protocolVersion,
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": "gzh", "version": ver},
			},
		}
	case "ping":
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}
	case "tools/list":
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{"tools": toolDefinitions()},
		}
	case "tools/call":
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return rpcResponse{JSONRPC: "2.0", ID: req.ID, Error: &rpcError{Code: -32602, Message: "invalid params"}}
		}
		res, err := h.callTool(ctx, params.Name, params.Arguments)
		if err != nil {
			return rpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Result: map[string]any{
					"isError": true,
					"content": []map[string]any{{"type": "text", "text": err.Error()}},
				},
			}
		}
		b, _ := json.Marshal(res)
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"content": []map[string]any{{"type": "text", "text": string(b)}},
			},
		}
	default:
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32601, Message: fmt.Sprintf("method not found: %s", req.Method)},
		}
	}
}

// argumentMap keeps field presence information so an explicit null or empty
// value is rejected instead of silently falling back to a default account or
// delete scope.
func argumentMap(raw json.RawMessage) (map[string]json.RawMessage, error) {
	if len(raw) == 0 {
		return map[string]json.RawMessage{}, nil
	}
	var args map[string]json.RawMessage
	if err := json.Unmarshal(raw, &args); err != nil {
		return nil, fmt.Errorf("工具参数须为 JSON 对象")
	}
	if args == nil {
		args = map[string]json.RawMessage{}
	}
	return args, nil
}

func optionalString(args map[string]json.RawMessage, key string) (string, bool, error) {
	raw, present := args[key]
	if !present {
		return "", false, nil
	}
	if string(bytes.TrimSpace(raw)) == "null" {
		return "", true, fmt.Errorf("参数 %s 不能为 null", key)
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", true, fmt.Errorf("参数 %s 须为字符串", key)
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return "", true, fmt.Errorf("参数 %s 不能为空", key)
	}
	return value, true, nil
}

func optionalInt(args map[string]json.RawMessage, key string) (int, bool, error) {
	raw, present := args[key]
	if !present {
		return 0, false, nil
	}
	if string(bytes.TrimSpace(raw)) == "null" {
		return 0, true, fmt.Errorf("参数 %s 不能为 null", key)
	}
	var value int
	if err := json.Unmarshal(raw, &value); err != nil {
		return 0, true, fmt.Errorf("参数 %s 须为整数", key)
	}
	return value, true, nil
}

func optionalBool(args map[string]json.RawMessage, key string) (bool, bool, error) {
	raw, present := args[key]
	if !present {
		return false, false, nil
	}
	if string(bytes.TrimSpace(raw)) == "null" {
		return false, true, fmt.Errorf("参数 %s 不能为 null", key)
	}
	var value bool
	if err := json.Unmarshal(raw, &value); err != nil {
		return false, true, fmt.Errorf("参数 %s 须为布尔值", key)
	}
	return value, true, nil
}

func (h *Handler) callTool(ctx context.Context, name string, rawArgs json.RawMessage) (any, error) {
	if len(rawArgs) == 0 {
		rawArgs = json.RawMessage("{}")
	}

	if name == "draft_preview" {
		var a struct {
			Dir, MD, HTML, Theme, CSS, Cover, Title, Author, Digest string
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return nil, err
		}
		opts := article.Options{Title: a.Title, Author: a.Author, Digest: a.Digest, CoverPath: a.Cover, Theme: a.Theme, CSSPath: a.CSS}
		if a.Dir != "" {
			return article.ReadDir(a.Dir, opts)
		}
		if a.MD != "" {
			return article.ReadMarkdown(a.MD, opts)
		}
		if a.HTML != "" {
			return article.ReadFile(a.HTML, opts)
		}
		return nil, fmt.Errorf("需要提供 dir、md 或 html")
	}

	if name == "profile_list" {
		if h.ProfileLister == nil {
			return []config.PublicProfile{}, nil
		}
		return h.ProfileLister()
	}

	args, err := argumentMap(rawArgs)
	if err != nil {
		return nil, err
	}
	profile, profileSet, err := optionalString(args, "profile")
	if err != nil {
		return nil, err
	}
	if !profileSet {
		profile = h.DefaultProfile
	}

	client, account, err := h.ClientFactory(profile)
	if err != nil {
		return nil, err
	}

	switch name {
	case "account_doctor":
		return client.Doctor(ctx), nil
	case "account_quota":
		var a struct{ Path string }
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return nil, err
		}
		return client.Quota(ctx, a.Path)

	case "draft_list":
		var a struct {
			Offset int
			Count  int
			Query  string
		}
		a.Count = 20
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return nil, err
		}
		page, err := client.List(ctx, a.Offset, a.Count)
		if err != nil {
			return nil, err
		}
		if a.Query != "" {
			filtered := make([]wechat.DraftSummary, 0, len(page.Items))
			for _, item := range page.Items {
				if strings.Contains(item.Title, a.Query) {
					filtered = append(filtered, item)
				}
			}
			page.Items = filtered
		}
		return page, nil
	case "draft_get":
		var a struct {
			ID    string
			Index int
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return nil, err
		}
		return client.Get(ctx, a.ID, a.Index)
	case "draft_pull":
		var a struct {
			ID    string
			Index int
			Dir   string
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return nil, err
		}
		if a.Dir == "" {
			return nil, fmt.Errorf("需要 dir")
		}
		return syncer.Pull(ctx, client, account, wechat.DraftRef{ID: a.ID, Index: a.Index}, a.Dir)
	case "draft_push":
		var a struct {
			Dir, MD, HTML, Theme, CSS, Cover, Title, Author, Digest, ID string
			Index                                                       int
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return nil, err
		}
		opts := article.Options{Title: a.Title, Author: a.Author, Digest: a.Digest, CoverPath: a.Cover, Theme: a.Theme, CSSPath: a.CSS}
		if a.Dir != "" {
			return syncer.PushDir(ctx, client, account, a.Dir, opts)
		}
		if a.MD != "" {
			var ref *wechat.DraftRef
			if a.ID != "" {
				ref = &wechat.DraftRef{ID: a.ID, Index: a.Index}
			}
			return syncer.PushMarkdown(ctx, client, account, a.MD, opts, ref)
		}
		if a.HTML != "" {
			var ref *wechat.DraftRef
			if a.ID != "" {
				ref = &wechat.DraftRef{ID: a.ID, Index: a.Index}
			}
			return syncer.PushFile(ctx, client, account, a.HTML, opts, ref)
		}
		return nil, fmt.Errorf("需要提供 dir、md 或 html")
	case "draft_delete":
		var a struct {
			ID    string
			Title string
			All   bool
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return nil, err
		}
		return client.Delete(ctx, a.ID, a.Title, a.All)

	case "material_count":
		return client.MaterialCount(ctx)
	case "material_list":
		var a struct {
			Type   string
			Offset int
			Count  int
		}
		a.Type = "image"
		a.Count = 20
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return nil, err
		}
		return client.MaterialList(ctx, a.Type, a.Offset, a.Count)
	case "material_upload":
		var a struct {
			File      string
			Type      string
			BodyImage bool
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return nil, err
		}
		if a.BodyImage {
			return client.UploadBodyImage(ctx, a.File)
		}
		return client.MaterialUpload(ctx, a.Type, a.File)
	case "material_delete":
		var a struct{ ID string }
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return nil, err
		}
		return client.MaterialDelete(ctx, a.ID)

	case "publish_list":
		var a struct {
			Offset    int
			Count     int
			NoContent *bool
		}
		a.Count = 20
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return nil, err
		}
		nc := true
		if a.NoContent != nil {
			nc = *a.NoContent
		}
		return client.PublishList(ctx, a.Offset, a.Count, nc)
	case "publish_get":
		var a struct{ ID string }
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return nil, err
		}
		return client.PublishGet(ctx, a.ID)
	case "publish_submit":
		var a struct{ ID string }
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return nil, err
		}
		return client.PublishSubmit(ctx, a.ID)
	case "publish_status":
		var a struct{ ID string }
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return nil, err
		}
		return client.PublishStatus(ctx, a.ID)
	case "publish_delete":
		var a struct{ ID string }
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return nil, err
		}
		if strings.TrimSpace(a.ID) == "" {
			return nil, fmt.Errorf("需要 id")
		}
		index, indexSet, err := optionalInt(args, "index")
		if err != nil {
			return nil, err
		}
		all, allSet, err := optionalBool(args, "all")
		if err != nil {
			return nil, err
		}
		if indexSet && allSet {
			return nil, fmt.Errorf("index 和 all 不能同时使用")
		}
		if !indexSet && !allSet {
			return nil, fmt.Errorf("需要 index（从 0 开始的列表序号）或 all=true")
		}
		if indexSet && index < 0 {
			return nil, fmt.Errorf("index 须为非负整数")
		}
		var idxPtr *int
		if indexSet {
			idxPtr = &index
		}
		return client.PublishDelete(ctx, a.ID, idxPtr, all)

	case "stats_query":
		var a struct {
			Metric, Begin, End string
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return nil, err
		}
		return client.Stats(ctx, a.Metric, a.Begin, a.End)

	case "comment_list":
		var a struct {
			MsgID int64
			Index int
			Begin int
			Count int
			Type  int
		}
		a.Count = 20
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return nil, err
		}
		return client.CommentList(ctx, a.MsgID, a.Index, a.Begin, a.Count, a.Type)
	case "comment_manage":
		var a struct {
			Action    string
			MsgID     int64
			Index     int
			CommentID int64
			Content   string
		}
		if err := json.Unmarshal(rawArgs, &a); err != nil {
			return nil, err
		}
		if a.Action == "reply" {
			return client.CommentReply(ctx, a.MsgID, a.Index, a.CommentID, a.Content)
		}
		return client.CommentAction(ctx, a.Action, a.MsgID, a.Index, a.CommentID)

	default:
		return nil, fmt.Errorf("未知工具：%s", name)
	}
}
