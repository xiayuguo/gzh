package article

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xiayuguo/gzh/internal/wechat"
)

func TestReadDirGeekWechatConvention(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "cover_900x383.png"), []byte("cover"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "pic.png"), []byte("img"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "summary.txt"), []byte("摘要：这是一句摘要\n\n备选标题：A"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "article.html"), []byte("<article><h1>旧版</h1><p>old</p></article>"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "article_wechat.html"), []byte(`<!doctype html>
<html><head><title>新版标题</title><style>p { color: #333; }</style></head>
<body>
<article>
<h1>新版标题</h1>
<div class="cover-svg"><svg></svg></div>
<p>正文内容</p>
<p><img src="pic.png" alt="配图"></p>
</article>
</body></html>`), 0o644)

	b, err := ReadDir(dir, Options{})
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if b.Title != "新版标题" {
		t.Fatalf("expected title 新版标题, got %q", b.Title)
	}
	if b.Digest != "这是一句摘要" {
		t.Fatalf("expected digest, got %q", b.Digest)
	}
	if !strings.HasSuffix(b.CoverPath, "cover_900x383.png") {
		t.Fatalf("expected cover_900x383.png, got %q", b.CoverPath)
	}
	if strings.Contains(b.HTML, "cover-svg") || strings.Contains(b.HTML, "<svg") {
		t.Fatalf("preview elements should be stripped: %s", b.HTML)
	}
	if !strings.Contains(b.HTML, "color: #333") {
		t.Fatalf("expected inlined CSS style: %s", b.HTML)
	}
}

func TestReadFileStandaloneMode(t *testing.T) {
	dir := t.TempDir()
	coverDir := t.TempDir()
	htmlPath := filepath.Join(dir, "post.html")
	coverPath := filepath.Join(coverDir, "thumb.jpg")
	_ = os.WriteFile(coverPath, []byte("jpg"), 0o644)
	_ = os.WriteFile(htmlPath, []byte(`<p>独立 HTML 正文</p>`), 0o644)

	b, err := ReadFile(htmlPath, Options{
		Title:     "独立文章",
		Author:    "Yuguo",
		Digest:    "独立摘要",
		CoverPath: coverPath,
	})
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if b.Title != "独立文章" || b.Author != "Yuguo" || b.Digest != "独立摘要" {
		t.Fatalf("unexpected metadata: %+v", b)
	}
	if b.CoverPath == "" {
		t.Fatal("expected resolved cover path")
	}
}

func TestWriteDirAndReimport(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "pulled")
	_, err := WriteDir(dir, &wechat.Article{
		Title:  "拉回测试",
		Author: "作者",
		Digest: "摘要",
		HTML:   `<p>段落一</p><p><img data-src="https://mmbiz.qpic.cn/a.png" alt="图"></p>`,
	})
	if err != nil {
		t.Fatalf("WriteDir: %v", err)
	}
	b, err := ReadDir(dir, Options{})
	if err != nil {
		t.Fatalf("re-ReadDir: %v", err)
	}
	if b.Title != "拉回测试" || !strings.Contains(b.HTML, "https://mmbiz.qpic.cn/a.png") {
		t.Fatalf("unexpected reimport: %+v", b)
	}
}

func TestReadMarkdownWithFrontmatterThemesAndCustomCSS(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "cover.png"), []byte("png"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "fig.png"), []byte("png"), 0o644)
	customCSS := filepath.Join(dir, "custom.css")
	_ = os.WriteFile(customCSS, []byte("h2 { letter-spacing: 2px; }"), 0o644)

	mdPath := filepath.Join(dir, "post.md")
	_ = os.WriteFile(mdPath, []byte(`---
title: 用 Go 写公众号工具
author: Yuguo
digest: 极简 Markdown 排版测试
cover: cover.png
theme: geek
---

# 用 Go 写公众号工具

## 一、核心亮点

支持 **GFM 表格** 与代码块：

| 模块 | 状态 |
|---|---|
| draft | 可用 |

![架构图](fig.png)
`), 0o644)

	b, err := ReadMarkdown(mdPath, Options{CSSPath: customCSS})
	if err != nil {
		t.Fatalf("ReadMarkdown: %v", err)
	}
	if b.Title != "用 Go 写公众号工具" || b.Author != "Yuguo" || b.Digest != "极简 Markdown 排版测试" {
		t.Fatalf("unexpected frontmatter metadata: %+v", b)
	}
	if !strings.HasSuffix(b.CoverPath, "cover.png") {
		t.Fatalf("expected cover.png, got %q", b.CoverPath)
	}
	if !strings.Contains(b.HTML, "border-left: 4px solid #2563eb") {
		t.Fatalf("expected geek theme inlined h2 style: %s", b.HTML)
	}
	if !strings.Contains(b.HTML, "letter-spacing: 2px") {
		t.Fatalf("expected custom CSS override inlined: %s", b.HTML)
	}
	if !strings.Contains(b.HTML, "<table") || !strings.Contains(b.HTML, "fig.png") {
		t.Fatalf("expected GFM table and resolved image: %s", b.HTML)
	}

	// Verify all built-in themes render cleanly.
	for _, theme := range AvailableThemes {
		if _, err := ReadMarkdown(mdPath, Options{Theme: theme}); err != nil {
			t.Fatalf("theme %s failed: %v", theme, err)
		}
	}
}
