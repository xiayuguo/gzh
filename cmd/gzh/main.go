package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/xiayuguo/gzh/internal/article"
	"github.com/xiayuguo/gzh/internal/config"
	"github.com/xiayuguo/gzh/internal/dotenv"
	"github.com/xiayuguo/gzh/internal/mcp"
	"github.com/xiayuguo/gzh/internal/syncer"
	"github.com/xiayuguo/gzh/internal/wechat"
)

var version = "0.1.0"

const usageText = `gzh — WeChat Official Account CLI & MCP Server

Usage:
  gzh [--profile NAME] draft <preview|render|list|get|pull|push|delete> [flags]
  gzh [--profile NAME] material <count|list|upload|upload-img|delete> [flags]
  gzh [--profile NAME] publish <list|get|submit|status|delete> [flags]
  gzh [--profile NAME] stats <user-summary|user-cumulate|article-summary|article-total|user-read|user-share> --begin YYYY-MM-DD --end YYYY-MM-DD
  gzh [--profile NAME] comment <list|reply|markelect|unmarkelect|delete|delete-reply> [flags]
  gzh [--profile NAME] doctor                  Probe credentials, IP whitelist, and read-only API permissions
  gzh [--profile NAME] quota --path CGI_PATH   Query API quota (e.g. /cgi-bin/draft/add)
  gzh profile <list|set|use|delete> [flags]    Manage multi-account profiles (~/.config/gzh/profiles.json)
  gzh mcp                                      Run built-in stdio MCP server
  gzh version

Environment (.env in current directory or binary directory is loaded automatically):
  WECHAT_APP_ID        Official Account AppID
  WECHAT_APP_SECRET    Official Account AppSecret
  GZH_PROFILE          Optional default profile name override
  GZH_CONFIG           Optional profiles.json path override
  WECHAT_TOKEN_URL     Optional fixed-IP relay URL for /cgi-bin/stable_token only
  WECHAT_API_BASE      Optional reverse-proxy base URL (default: https://api.weixin.qq.com)
  WECHAT_PROXY_TOKEN   Optional X-Proxy-Token header sent only to custom TOKEN_URL / API_BASE
  WECHAT_HTTP_PROXY    Optional HTTP/SOCKS proxy URL (fallback: HTTPS_PROXY / HTTP_PROXY)
`

// envPaths returns the dotenv files searched on every command: the current
// project first, then the directory containing the binary.
func envPaths() []string {
	paths := []string{".env"}
	if exe, err := os.Executable(); err == nil {
		paths = append(paths, filepath.Join(filepath.Dir(exe), ".env"))
	}
	return paths
}

// extractProfile strips --profile NAME / --profile=NAME from anywhere in args.
func extractProfile(args []string) (string, []string, error) {
	var profile string
	cleaned := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--profile" {
			if i+1 >= len(args) {
				return "", nil, errors.New("--profile 需要指定账号名称")
			}
			profile = strings.TrimSpace(args[i+1])
			if profile == "" {
				return "", nil, errors.New("--profile 需要指定账号名称")
			}
			i++
			continue
		}
		if strings.HasPrefix(arg, "--profile=") {
			profile = strings.TrimSpace(strings.TrimPrefix(arg, "--profile="))
			if profile == "" {
				return "", nil, errors.New("--profile 需要指定账号名称")
			}
			continue
		}
		cleaned = append(cleaned, arg)
	}
	return profile, cleaned, nil
}

func makeClient(profileName string) (*wechat.Client, string, error) {
	storePath, err := config.DefaultPath()
	if err != nil {
		return nil, "", err
	}
	// .env is only trusted for the single-account credential path; saved
	// profiles never inherit relay endpoints from a project directory.
	lookup, _ := dotenv.Lookup(envPaths()...)
	cfg, _, err := config.Resolve(storePath, profileName, lookup)
	if err != nil {
		return nil, "", err
	}
	client, err := wechat.NewClient(cfg)
	if err != nil {
		return nil, "", err
	}
	return client, cfg.AppID, nil
}

func listProfiles() ([]config.PublicProfile, error) {
	storePath, err := config.DefaultPath()
	if err != nil {
		return nil, err
	}
	st, err := config.LoadStore(storePath)
	if err != nil {
		return nil, err
	}
	return st.ListPublic(), nil
}

func printJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

func run(ctx context.Context, rawArgs []string) error {
	profileName, args, err := extractProfile(rawArgs)
	if err != nil {
		return err
	}
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Print(usageText)
		return nil
	}

	group := args[0]
	rest := args[1:]

	switch group {
	case "version", "-v", "--version":
		fmt.Printf("gzh %s\n", version)
		return nil
	case "mcp":
		h := &mcp.Handler{
			ClientFactory:  makeClient,
			ProfileLister:  listProfiles,
			Version:        version,
			DefaultProfile: profileName,
		}
		return h.ServeStdio(ctx, os.Stdin, os.Stdout)
	case "profile":
		return runProfile(rest)
	case "doctor":
		client, _, err := makeClient(profileName)
		if err != nil {
			return err
		}
		return printJSON(client.Doctor(ctx))
	case "quota":
		fs := flag.NewFlagSet("quota", flag.ContinueOnError)
		cgiPath := fs.String("path", "/cgi-bin/draft/add", "WeChat API cgi_path")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		client, _, err := makeClient(profileName)
		if err != nil {
			return err
		}
		res, err := client.Quota(ctx, *cgiPath)
		if err != nil {
			return err
		}
		return printJSON(res)
	case "draft":
		return runDraft(ctx, profileName, rest)
	case "material":
		return runMaterial(ctx, profileName, rest)
	case "publish":
		return runPublish(ctx, profileName, rest)
	case "stats":
		return runStats(ctx, profileName, rest)
	case "comment":
		return runComment(ctx, profileName, rest)
	default:
		return fmt.Errorf("未知命令分组：%s\n\n%s", group, usageText)
	}
}

func runProfile(args []string) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		fmt.Println("Usage: gzh profile <list|set|use|delete> [flags]")
		return nil
	}
	storePath, err := config.DefaultPath()
	if err != nil {
		return err
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "list":
		st, err := config.LoadStore(storePath)
		if err != nil {
			return err
		}
		return printJSON(map[string]any{
			"configPath": storePath,
			"default":    st.Default,
			"profiles":   st.ListPublic(),
		})
	case "set":
		fs := flag.NewFlagSet("profile set", flag.ContinueOnError)
		name := fs.String("name", "", "Profile name (e.g. main, tech)")
		appID := fs.String("app-id", "", "WeChat Official Account AppID")
		appSecret := fs.String("app-secret", "", "WeChat Official Account AppSecret")
		tokenURL := fs.String("token-url", "", "Optional WECHAT_TOKEN_URL")
		apiBase := fs.String("api-base", "", "Optional WECHAT_API_BASE")
		proxyToken := fs.String("proxy-token", "", "Optional WECHAT_PROXY_TOKEN")
		httpProxy := fs.String("http-proxy", "", "Optional WECHAT_HTTP_PROXY")
		setDefault := fs.Bool("default", false, "Set as default profile")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		nameVal := strings.TrimSpace(*name)
		if nameVal == "" || strings.TrimSpace(*appID) == "" || strings.TrimSpace(*appSecret) == "" {
			return errors.New("需要 --name、--app-id 和 --app-secret")
		}
		var isDefault bool
		if err := config.UpdateStore(storePath, func(st *config.Store) error {
			st.Profiles[nameVal] = config.Profile{
				AppID:      strings.TrimSpace(*appID),
				AppSecret:  strings.TrimSpace(*appSecret),
				TokenURL:   strings.TrimSpace(*tokenURL),
				APIBase:    strings.TrimSpace(*apiBase),
				ProxyToken: strings.TrimSpace(*proxyToken),
				HTTPProxy:  strings.TrimSpace(*httpProxy),
			}
			if *setDefault || st.Default == "" {
				st.Default = nameVal
			}
			isDefault = st.Default == nameVal
			return nil
		}); err != nil {
			return err
		}
		return printJSON(map[string]any{
			"saved":      nameVal,
			"appId":      strings.TrimSpace(*appID),
			"default":    isDefault,
			"configPath": storePath,
		})
	case "use":
		fs := flag.NewFlagSet("profile use", flag.ContinueOnError)
		name := fs.String("name", "", "Profile name to set as default")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		nameVal := strings.TrimSpace(*name)
		if nameVal == "" {
			return errors.New("需要 --name")
		}
		if err := config.UpdateStore(storePath, func(st *config.Store) error {
			if _, ok := st.Profiles[nameVal]; !ok {
				return fmt.Errorf("未找到账号配置 profile %q", nameVal)
			}
			st.Default = nameVal
			return nil
		}); err != nil {
			return err
		}
		return printJSON(map[string]any{"default": nameVal})
	case "delete":
		fs := flag.NewFlagSet("profile delete", flag.ContinueOnError)
		name := fs.String("name", "", "Profile name to delete")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		nameVal := strings.TrimSpace(*name)
		if nameVal == "" {
			return errors.New("需要 --name")
		}
		var newDefault string
		if err := config.UpdateStore(storePath, func(st *config.Store) error {
			if _, ok := st.Profiles[nameVal]; !ok {
				return fmt.Errorf("未找到账号配置 profile %q", nameVal)
			}
			delete(st.Profiles, nameVal)
			if st.Default == nameVal {
				st.Default = ""
			}
			newDefault = st.Default
			return nil
		}); err != nil {
			return err
		}
		return printJSON(map[string]any{"deleted": nameVal, "default": newDefault})
	default:
		return fmt.Errorf("未知 profile 子命令：%s", sub)
	}
}

func runDraft(ctx context.Context, profileName string, args []string) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		fmt.Println("Usage: gzh draft <preview|render|list|get|pull|push|delete> [flags]")
		return nil
	}
	sub, rest := args[0], args[1:]
	switch sub {
	case "preview":
		fs := flag.NewFlagSet("draft preview", flag.ContinueOnError)
		dir := fs.String("dir", "", "Local article directory")
		htmlPath := fs.String("html", "", "Standalone HTML file")
		mdPath := fs.String("md", "", "Standalone Markdown file")
		theme := fs.String("theme", "", "Built-in theme for --md: clean|geek|warm|none")
		cssPath := fs.String("css", "", "Custom CSS file path for --md")
		cover := fs.String("cover", "", "Cover image path override")
		title := fs.String("title", "", "Title override")
		author := fs.String("author", "", "Author override")
		digest := fs.String("digest", "", "Digest override")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		opts := article.Options{Title: *title, Author: *author, Digest: *digest, CoverPath: *cover, Theme: *theme, CSSPath: *cssPath}
		var (
			res *article.Bundle
			err error
		)
		switch {
		case *dir != "":
			res, err = article.ReadDir(*dir, opts)
		case *mdPath != "":
			res, err = article.ReadMarkdown(*mdPath, opts)
		case *htmlPath != "":
			res, err = article.ReadFile(*htmlPath, opts)
		default:
			return errors.New("需要 --dir、--md 或 --html")
		}
		if err != nil {
			return err
		}
		return printJSON(res)

	case "render":
		fs := flag.NewFlagSet("draft render", flag.ContinueOnError)
		mdPath := fs.String("md", "", "Markdown file to render")
		theme := fs.String("theme", "clean", "Built-in theme: clean|geek|warm|none")
		cssPath := fs.String("css", "", "Optional custom CSS file")
		out := fs.String("out", "", "Write rendered HTML to file (default stdout)")
		title := fs.String("title", "", "Title override")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if *mdPath == "" {
			return errors.New("需要 --md")
		}
		docHTML, b, err := article.RenderMarkdownDocument(*mdPath, article.Options{Title: *title, Theme: *theme, CSSPath: *cssPath})
		if err != nil {
			return err
		}
		if *out != "" {
			if err := os.WriteFile(*out, []byte(docHTML), 0o644); err != nil {
				return err
			}
			return printJSON(map[string]any{"out": *out, "title": b.Title, "theme": *theme})
		}
		fmt.Print(docHTML)
		return nil

	case "list":
		fs := flag.NewFlagSet("draft list", flag.ContinueOnError)
		offset := fs.Int("offset", 0, "Pagination offset")
		count := fs.Int("count", 20, "Page size (1-20)")
		query := fs.String("query", "", "Filter titles on current page")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		client, _, err := makeClient(profileName)
		if err != nil {
			return err
		}
		page, err := client.List(ctx, *offset, *count)
		if err != nil {
			return err
		}
		if *query != "" {
			filtered := make([]wechat.DraftSummary, 0, len(page.Items))
			for _, item := range page.Items {
				if strings.Contains(item.Title, *query) {
					filtered = append(filtered, item)
				}
			}
			page.Items = filtered
		}
		return printJSON(page)

	case "get":
		fs := flag.NewFlagSet("draft get", flag.ContinueOnError)
		id := fs.String("id", "", "Draft media_id")
		index := fs.Int("index", 0, "Article index (0-based)")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if *id == "" {
			return errors.New("需要 --id")
		}
		client, _, err := makeClient(profileName)
		if err != nil {
			return err
		}
		art, err := client.Get(ctx, *id, *index)
		if err != nil {
			return err
		}
		return printJSON(art)

	case "pull":
		fs := flag.NewFlagSet("draft pull", flag.ContinueOnError)
		id := fs.String("id", "", "Draft media_id")
		index := fs.Int("index", 0, "Article index (0-based)")
		dir := fs.String("dir", "", "New local directory to create")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if *id == "" || *dir == "" {
			return errors.New("需要 --id 和 --dir")
		}
		client, account, err := makeClient(profileName)
		if err != nil {
			return err
		}
		st, err := syncer.Pull(ctx, client, account, wechat.DraftRef{ID: *id, Index: *index}, *dir)
		if err != nil {
			return err
		}
		return printJSON(st)

	case "push":
		fs := flag.NewFlagSet("draft push", flag.ContinueOnError)
		dir := fs.String("dir", "", "Local article directory")
		htmlPath := fs.String("html", "", "Standalone HTML file")
		mdPath := fs.String("md", "", "Standalone Markdown file")
		theme := fs.String("theme", "", "Built-in theme for --md: clean|geek|warm|none")
		cssPath := fs.String("css", "", "Custom CSS file path for --md")
		cover := fs.String("cover", "", "Cover image path override")
		title := fs.String("title", "", "Title override")
		author := fs.String("author", "", "Author override")
		digest := fs.String("digest", "", "Digest override")
		id := fs.String("id", "", "Optional draft media_id to update in standalone --html/--md mode")
		index := fs.Int("index", 0, "Article index when updating with --id")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		client, account, err := makeClient(profileName)
		if err != nil {
			return err
		}
		opts := article.Options{Title: *title, Author: *author, Digest: *digest, CoverPath: *cover, Theme: *theme, CSSPath: *cssPath}
		var st *syncer.State
		switch {
		case *dir != "":
			st, err = syncer.PushDir(ctx, client, account, *dir, opts)
		case *mdPath != "":
			var ref *wechat.DraftRef
			if *id != "" {
				ref = &wechat.DraftRef{ID: *id, Index: *index}
			}
			st, err = syncer.PushMarkdown(ctx, client, account, *mdPath, opts, ref)
		case *htmlPath != "":
			var ref *wechat.DraftRef
			if *id != "" {
				ref = &wechat.DraftRef{ID: *id, Index: *index}
			}
			st, err = syncer.PushFile(ctx, client, account, *htmlPath, opts, ref)
		default:
			return errors.New("需要 --dir、--md 或 --html")
		}
		if err != nil {
			return err
		}
		return printJSON(st)

	case "delete":
		fs := flag.NewFlagSet("draft delete", flag.ContinueOnError)
		id := fs.String("id", "", "Draft media_id")
		title := fs.String("title", "", "Exact title of the first article in the draft")
		all := fs.Bool("all", false, "Confirm deleting a multi-article draft group")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if *id == "" {
			return errors.New("需要 --id")
		}
		if *title == "" {
			return errors.New("删除草稿需要 --title 核对首篇标题")
		}
		client, _, err := makeClient(profileName)
		if err != nil {
			return err
		}
		res, err := client.Delete(ctx, *id, *title, *all)
		if err != nil {
			return err
		}
		return printJSON(res)

	default:
		return fmt.Errorf("未知 draft 子命令：%s", sub)
	}
}

func runMaterial(ctx context.Context, profileName string, args []string) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		fmt.Println("Usage: gzh material <count|list|upload|upload-img|delete> [flags]")
		return nil
	}
	sub, rest := args[0], args[1:]
	client, _, err := makeClient(profileName)
	if err != nil {
		return err
	}
	switch sub {
	case "count":
		res, err := client.MaterialCount(ctx)
		if err != nil {
			return err
		}
		return printJSON(res)
	case "list":
		fs := flag.NewFlagSet("material list", flag.ContinueOnError)
		typ := fs.String("type", "image", "Material type: image|voice|video|news")
		offset := fs.Int("offset", 0, "Pagination offset")
		count := fs.Int("count", 20, "Page size (1-20)")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		res, err := client.MaterialList(ctx, *typ, *offset, *count)
		if err != nil {
			return err
		}
		return printJSON(res)
	case "upload":
		fs := flag.NewFlagSet("material upload", flag.ContinueOnError)
		typ := fs.String("type", "image", "Material type: image|thumb")
		file := fs.String("file", "", "Local image file path")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if *file == "" {
			return errors.New("需要 --file")
		}
		res, err := client.MaterialUpload(ctx, *typ, *file)
		if err != nil {
			return err
		}
		return printJSON(res)
	case "upload-img":
		fs := flag.NewFlagSet("material upload-img", flag.ContinueOnError)
		file := fs.String("file", "", "Local JPG/PNG file path (<= 1 MiB)")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if *file == "" {
			return errors.New("需要 --file")
		}
		res, err := client.UploadBodyImage(ctx, *file)
		if err != nil {
			return err
		}
		return printJSON(res)
	case "delete":
		fs := flag.NewFlagSet("material delete", flag.ContinueOnError)
		id := fs.String("id", "", "Material media_id")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		res, err := client.MaterialDelete(ctx, *id)
		if err != nil {
			return err
		}
		return printJSON(res)
	default:
		return fmt.Errorf("未知 material 子命令：%s", sub)
	}
}

func runPublish(ctx context.Context, profileName string, args []string) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		fmt.Println("Usage: gzh publish <list|get|submit|status|delete> [flags]")
		return nil
	}
	sub, rest := args[0], args[1:]
	client, _, err := makeClient(profileName)
	if err != nil {
		return err
	}
	switch sub {
	case "list":
		fs := flag.NewFlagSet("publish list", flag.ContinueOnError)
		offset := fs.Int("offset", 0, "Pagination offset")
		count := fs.Int("count", 20, "Page size (1-20)")
		noContent := fs.Bool("no-content", true, "Omit HTML body in list response")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		res, err := client.PublishList(ctx, *offset, *count, *noContent)
		if err != nil {
			return err
		}
		return printJSON(res)
	case "get":
		fs := flag.NewFlagSet("publish get", flag.ContinueOnError)
		id := fs.String("id", "", "Published article_id")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		res, err := client.PublishGet(ctx, *id)
		if err != nil {
			return err
		}
		return printJSON(res)
	case "submit":
		fs := flag.NewFlagSet("publish submit", flag.ContinueOnError)
		id := fs.String("id", "", "Draft media_id to publish")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		res, err := client.PublishSubmit(ctx, *id)
		if err != nil {
			return err
		}
		return printJSON(res)
	case "status":
		fs := flag.NewFlagSet("publish status", flag.ContinueOnError)
		id := fs.String("id", "", "publish_id")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		res, err := client.PublishStatus(ctx, *id)
		if err != nil {
			return err
		}
		return printJSON(res)
	case "delete":
		fs := flag.NewFlagSet("publish delete", flag.ContinueOnError)
		id := fs.String("id", "", "Published article_id")
		index := fs.Int("index", 0, "Zero-based article index from publish list")
		all := fs.Bool("all", false, "Delete the entire published record")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if strings.TrimSpace(*id) == "" {
			return errors.New("需要 --id")
		}
		indexSet := false
		fs.Visit(func(f *flag.Flag) {
			if f.Name == "index" {
				indexSet = true
			}
		})
		if indexSet && *all {
			return errors.New("--index 和 --all 不能同时使用")
		}
		if !indexSet && !*all {
			return errors.New("请用 --index 指定单篇（从 0 开始），或传 --all 删除整组")
		}
		if indexSet && *index < 0 {
			return errors.New("--index 须为从 0 开始的整数")
		}
		var idxPtr *int
		if indexSet {
			idxPtr = index
		}
		res, err := client.PublishDelete(ctx, *id, idxPtr, *all)
		if err != nil {
			return err
		}
		return printJSON(res)
	default:
		return fmt.Errorf("未知 publish 子命令：%s", sub)
	}
}

func runStats(ctx context.Context, profileName string, args []string) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		fmt.Println("Usage: gzh stats <user-summary|user-cumulate|article-summary|article-total|user-read|user-share> --begin YYYY-MM-DD --end YYYY-MM-DD")
		return nil
	}
	metric, rest := args[0], args[1:]
	fs := flag.NewFlagSet("stats", flag.ContinueOnError)
	begin := fs.String("begin", "", "Begin date YYYY-MM-DD")
	end := fs.String("end", "", "End date YYYY-MM-DD")
	if err := fs.Parse(rest); err != nil {
		return err
	}
	if *begin == "" || *end == "" {
		return errors.New("需要 --begin 和 --end（YYYY-MM-DD）")
	}
	client, _, err := makeClient(profileName)
	if err != nil {
		return err
	}
	res, err := client.Stats(ctx, metric, *begin, *end)
	if err != nil {
		return err
	}
	return printJSON(res)
}

func runComment(ctx context.Context, profileName string, args []string) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		fmt.Println("Usage: gzh comment <list|reply|markelect|unmarkelect|delete|delete-reply> [flags]")
		return nil
	}
	sub, rest := args[0], args[1:]
	client, _, err := makeClient(profileName)
	if err != nil {
		return err
	}
	switch sub {
	case "list":
		fs := flag.NewFlagSet("comment list", flag.ContinueOnError)
		msgID := fs.Int64("msg-id", 0, "msg_data_id")
		index := fs.Int("index", 0, "Article index (0-based)")
		begin := fs.Int("begin", 0, "Offset")
		count := fs.Int("count", 20, "Page size (1-50)")
		typ := fs.Int("type", 0, "0=all, 1=normal, 2=elected")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		res, err := client.CommentList(ctx, *msgID, *index, *begin, *count, *typ)
		if err != nil {
			return err
		}
		return printJSON(res)
	case "reply":
		fs := flag.NewFlagSet("comment reply", flag.ContinueOnError)
		msgID := fs.Int64("msg-id", 0, "msg_data_id")
		index := fs.Int("index", 0, "Article index (0-based)")
		commentID := fs.Int64("comment-id", 0, "user_comment_id")
		content := fs.String("content", "", "Reply text")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		res, err := client.CommentReply(ctx, *msgID, *index, *commentID, *content)
		if err != nil {
			return err
		}
		return printJSON(res)
	case "markelect", "unmarkelect", "delete", "delete-reply":
		fs := flag.NewFlagSet("comment "+sub, flag.ContinueOnError)
		msgID := fs.Int64("msg-id", 0, "msg_data_id")
		index := fs.Int("index", 0, "Article index (0-based)")
		commentID := fs.Int64("comment-id", 0, "user_comment_id")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		res, err := client.CommentAction(ctx, sub, *msgID, *index, *commentID)
		if err != nil {
			return err
		}
		return printJSON(res)
	default:
		return fmt.Errorf("未知 comment 子命令：%s", sub)
	}
}

func main() {
	if err := run(context.Background(), os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(1)
	}
}
