package article

import (
	"bytes"
	"embed"
	"fmt"
	"html"
	"os"
	"path/filepath"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	gmhtml "github.com/yuin/goldmark/renderer/html"
)

//go:embed themes/*.css
var embeddedThemes embed.FS

// AvailableThemes lists the built-in WeChat layout themes.
var AvailableThemes = []string{"clean", "geek", "warm"}

type frontmatter struct {
	Title  string
	Author string
	Digest string
	Cover  string
	Theme  string
}

func parseFrontmatter(raw string) (frontmatter, string) {
	var fm frontmatter
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	if !strings.HasPrefix(normalized, "---\n") {
		return fm, normalized
	}
	rest := normalized[4:]
	end := strings.Index(rest, "\n---\n")
	if end < 0 {
		if strings.HasSuffix(rest, "\n---") {
			end = len(rest) - 4
		} else {
			return fm, normalized
		}
	}
	header := rest[:end]
	body := rest[end+4:]
	body = strings.TrimPrefix(body, "\n")

	for _, line := range strings.Split(header, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		k = strings.ToLower(strings.TrimSpace(k))
		v = strings.TrimSpace(v)
		if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
			v = v[1 : len(v)-1]
		}
		switch k {
		case "title":
			fm.Title = v
		case "author":
			fm.Author = v
		case "digest", "description", "summary":
			fm.Digest = v
		case "cover", "image":
			fm.Cover = v
		case "theme":
			fm.Theme = v
		}
	}
	return fm, body
}

func loadThemeCSS(themeName, customCSSPath string) (string, error) {
	if themeName == "" {
		themeName = "clean"
	}
	var css strings.Builder
	if themeName != "none" {
		raw, err := embeddedThemes.ReadFile("themes/" + themeName + ".css")
		if err != nil {
			return "", fmt.Errorf("未知主题 %q（可选：%s，或传 none 仅使用 --css）", themeName, strings.Join(AvailableThemes, " / "))
		}
		css.Write(raw)
		css.WriteByte('\n')
	}
	if customCSSPath != "" {
		extra, err := os.ReadFile(customCSSPath)
		if err != nil {
			return "", fmt.Errorf("读取自定义 CSS 失败：%w", err)
		}
		css.Write(extra)
		css.WriteByte('\n')
	}
	return css.String(), nil
}

// ReadMarkdown renders a Markdown file (with optional YAML frontmatter) into a WeChat-ready Bundle.
func ReadMarkdown(mdPath string, opts Options) (*Bundle, error) {
	abs, err := filepath.Abs(mdPath)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(abs)
	if err != nil {
		return nil, fmt.Errorf("读取 Markdown 文件失败：%w", err)
	}
	fm, bodyMD := parseFrontmatter(string(raw))

	theme := firstNonEmpty(opts.Theme, fm.Theme, "clean")
	cssText, err := loadThemeCSS(theme, opts.CSSPath)
	if err != nil {
		return nil, err
	}

	md := goldmark.New(
		goldmark.WithExtensions(extension.GFM),
		goldmark.WithRendererOptions(gmhtml.WithUnsafe()),
	)
	var rendered bytes.Buffer
	if err := md.Convert([]byte(bodyMD), &rendered); err != nil {
		return nil, fmt.Errorf("渲染 Markdown 失败：%w", err)
	}

	mergedOpts := Options{
		Title:     firstNonEmpty(opts.Title, fm.Title),
		Author:    firstNonEmpty(opts.Author, fm.Author),
		Digest:    firstNonEmpty(opts.Digest, fm.Digest),
		CoverPath: firstNonEmpty(opts.CoverPath, fm.Cover),
		Theme:     theme,
		CSSPath:   opts.CSSPath,
	}

	docHTML := fmt.Sprintf("<!doctype html>\n<html lang=\"zh-CN\"><head><meta charset=\"utf-8\"><style>\n%s\n</style></head><body>\n<section id=\"wechat-content\">\n%s\n</section>\n</body></html>",
		cssText, rendered.String())

	dir := filepath.Dir(abs)
	return parseHTMLContent(docHTML, abs, dir, bodyMD, "", "", mergedOpts, false)
}

// RenderMarkdownDocument returns a complete previewable HTML document with inlined WeChat styles.
func RenderMarkdownDocument(mdPath string, opts Options) (string, *Bundle, error) {
	b, err := ReadMarkdown(mdPath, opts)
	if err != nil {
		return "", nil, err
	}
	doc := fmt.Sprintf("<!doctype html>\n<html lang=\"zh-CN\">\n<head>\n<meta charset=\"utf-8\">\n<meta name=\"viewport\" content=\"width=device-width, initial-scale=1\">\n<title>%s</title>\n<style>body{max-width:680px;margin:32px auto;padding:0 16px;background:#fff;}</style>\n</head>\n<body>\n%s\n</body>\n</html>\n",
		html.EscapeString(b.Title), b.HTML)
	return doc, b, nil
}
