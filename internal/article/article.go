package article

import (
	"fmt"
	"html"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/PuerkitoBio/goquery"
	xhtml "golang.org/x/net/html"

	"github.com/xiayuguo/gzh/internal/wechat"
)

const (
	previewElements = ".cover-svg, .cover-img, .summary-card, .tip-bar, #copy-btn, #copyBtn, [data-preview-only]"
	unsafeElements  = "script, style, iframe, object, embed, form, input, button, link, meta, base, template, noscript, svg, math"
)

var (
	htmlFiles       = []string{"article_wechat.html", "article-wechat.html", "article.html"}
	coverFiles      = []string{"cover.png", "cover_900x383.png", "cover.jpg", "cover.jpeg"}
	bodyCandidates  = []string{"[data-wechat-draft-body]", "#wechat-content", "#article-content", "article", "main"}
	reSpaces        = regexp.MustCompile(`\s+`)
	reRasterDataURL = regexp.MustCompile(`(?i)^data:image/(?:png|jpeg|gif|webp);base64,[a-z0-9+/]+={0,2}$`)
	reHTTPURL       = regexp.MustCompile(`(?i)^https?://`)
	reScheme        = regexp.MustCompile(`(?i)^[a-z][a-z0-9+.-]*:`)
	reFileScheme    = regexp.MustCompile(`(?i)^file:`)
	reInheritedCSS  = regexp.MustCompile(`(?i)^(?:font(?:-[a-z]+)?|color|line-height|letter-spacing|text-align|text-indent|white-space|word-break|overflow-wrap|direction)\s*:`)
	reCSSComment    = regexp.MustCompile(`(?s)/\*.*?\*/`)
	reAtRule        = regexp.MustCompile(`(?s)@[^{};]+\{(?:[^{}]|\{[^{}]*\})*\}`)
	reCSSRule       = regexp.MustCompile(`([^{}]+)\{([^{}]+)\}`)
	rePseudo        = regexp.MustCompile(`::|:(?:before|after|hover|focus|active|visited)\b`)
	reIDSel         = regexp.MustCompile(`#[\w-]+`)
	reClassSel      = regexp.MustCompile(`\.[\w-]+|\[[^\]]+\]|:[\w-]+`)
	reTagSel        = regexp.MustCompile(`(?:^|[\s>+~])\w+`)
	reMDTitle       = regexp.MustCompile(`(?m)^#\s+(.+)$`)
	reMDUnescape    = regexp.MustCompile(`\\([\\` + "`" + `*_[\]<>#])`)
	reMDDigest      = regexp.MustCompile(`(?m)^# .+\r?\n\s*>[ \t]*(.+)$`)
	reSummaryPrefix = regexp.MustCompile(`^摘要\s*[:：]\s*`)
	reSummarySplit  = regexp.MustCompile(`\n\s*\n|\n备选标题[:：]`)
	reCoverSrc      = regexp.MustCompile(`(?i)^\.?/?cover(?:_900x383)?\.(?:png|jpe?g)$`)
	reDangerousHref = regexp.MustCompile(`(?i)^(?:(?:javascript|vbscript):|data:text/html)`)
	reDangerousCSS  = regexp.MustCompile(`(?i)url\s*\(|expression\s*\(|@import|\\`)
	reCoverClean    = regexp.MustCompile(`[\x00-\x20]`)
	reBackticks     = regexp.MustCompile("`+")
	reMDEscape      = regexp.MustCompile(`[\\` + "`" + `*_[\]<>#]`)
	reCoverMeta     = regexp.MustCompile(`^h([1-6])$`)
)

// Options provides optional metadata/file overrides for directory, standalone HTML, and Markdown modes.
type Options struct {
	Title     string
	Author    string
	Digest    string
	CoverPath string
	Theme     string // clean (default), geek, warm
	CSSPath   string // optional custom CSS file path
}

// Bundle is the parsed local article ready for preview or upload.
type Bundle struct {
	Title      string `json:"title"`
	HTML       string `json:"html"`
	CoverPath  string `json:"coverPath,omitempty"`
	Digest     string `json:"digest,omitempty"`
	Author     string `json:"author,omitempty"`
	AssetsRoot string `json:"-"`
}

// ToWeChat converts a Bundle into a wechat.Article for API create/update.
func (b *Bundle) ToWeChat() *wechat.Article {
	return &wechat.Article{
		Title:      b.Title,
		HTML:       b.HTML,
		CoverPath:  b.CoverPath,
		Digest:     b.Digest,
		Author:     b.Author,
		AssetsRoot: b.AssetsRoot,
	}
}

func compactText(s string) string {
	return strings.TrimSpace(reSpaces.ReplaceAllString(s, " "))
}

func firstExisting(dir string, names []string) string {
	for _, name := range names {
		p := filepath.Join(dir, name)
		if info, err := os.Stat(p); err == nil && info.Mode().IsRegular() {
			return p
		}
	}
	return ""
}

func readOptional(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(raw)
}

func summaryText(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	lines := strings.Split(raw, "\n")
	lines[0] = reSummaryPrefix.ReplaceAllString(lines[0], "")
	joined := strings.TrimLeft(strings.Join(lines, "\n"), " \t\n")
	parts := reSummarySplit.Split(joined, 2)
	return compactText(parts[0])
}

func resolveLocalImage(directory, ref string, enforceRoot bool) (string, error) {
	p := ref
	if reFileScheme.MatchString(ref) {
		u, err := url.Parse(ref)
		if err != nil {
			return "", fmt.Errorf("无效的图片路径：%s", ref)
		}
		p = u.Path
	} else if !filepath.IsAbs(ref) {
		cleanRef := strings.SplitN(ref, "?", 2)[0]
		cleanRef = strings.SplitN(cleanRef, "#", 2)[0]
		if decoded, err := url.PathUnescape(cleanRef); err == nil {
			cleanRef = decoded
		}
		p = filepath.Join(directory, cleanRef)
	}
	actual, err := filepath.EvalSymlinks(p)
	if err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("正文或封面图片不存在：%s", p)
		}
		return "", err
	}
	if enforceRoot && directory != "" {
		actualRoot, err := filepath.EvalSymlinks(directory)
		if err != nil {
			return "", err
		}
		rel, err := filepath.Rel(actualRoot, actual)
		if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
			return "", fmt.Errorf("图片必须位于文章目录内：%s", p)
		}
	}
	info, err := os.Stat(actual)
	if err != nil || !info.Mode().IsRegular() {
		return "", fmt.Errorf("图片不是普通文件：%s", p)
	}
	return actual, nil
}

func findArticleRoot(doc *goquery.Document) (*goquery.Selection, error) {
	for _, sel := range bodyCandidates {
		matched := doc.Find(sel)
		if matched.Length() > 1 {
			return nil, fmt.Errorf("正文选择器 %s 匹配多处，请明确正文容器", sel)
		}
		if matched.Length() == 1 {
			return matched, nil
		}
	}
	h1 := doc.Find("body h1").First()
	if h1.Length() > 0 {
		parent := h1.Parent()
		if parent.ChildrenFiltered("p, h2, section, blockquote").Length() > 0 {
			return parent, nil
		}
	}
	return doc.Find("body"), nil
}

type cssDecl struct {
	spec  [3]int
	order int
	decl  string
}

func inlineTemplateStyles(doc *goquery.Document, root *goquery.Selection) {
	var cssBuilder strings.Builder
	doc.Find("head style").Each(func(_ int, s *goquery.Selection) {
		cssBuilder.WriteString(s.Text())
		cssBuilder.WriteByte('\n')
	})
	css := reCSSComment.ReplaceAllString(cssBuilder.String(), "")
	css = reAtRule.ReplaceAllString(css, "")
	if strings.TrimSpace(css) == "" {
		return
	}

	byNode := map[*xhtml.Node][]cssDecl{}
	order := 0
	for _, m := range reCSSRule.FindAllStringSubmatch(css, -1) {
		selectors := strings.Split(m[1], ",")
		decl := strings.TrimSpace(m[2])
		if decl == "" {
			continue
		}
		for _, sel := range selectors {
			sel = strings.TrimSpace(sel)
			if sel == "" || rePseudo.MatchString(sel) {
				continue
			}
			spec := [3]int{
				len(reIDSel.FindAllString(sel, -1)),
				len(reClassSel.FindAllString(sel, -1)),
				len(reTagSel.FindAllString(sel, -1)),
			}
			// Match root itself and descendants safely (ignore unsupported CSS selectors).
			func() {
				defer func() { _ = recover() }()
				matched := root.Filter(sel).AddSelection(root.Find(sel))
				for _, node := range matched.Nodes {
					byNode[node] = append(byNode[node], cssDecl{spec: spec, order: order, decl: decl})
				}
			}()
			order++
		}
	}

	for node, decls := range byNode {
		sort.Slice(decls, func(i, j int) bool {
			if decls[i].spec != decls[j].spec {
				for k := 0; k < 3; k++ {
					if decls[i].spec[k] != decls[j].spec[k] {
						return decls[i].spec[k] < decls[j].spec[k]
					}
				}
			}
			return decls[i].order < decls[j].order
		})
		el := doc.FindNodes(node)
		existing, _ := el.Attr("style")
		parts := make([]string, 0, len(decls)+1)
		for _, d := range decls {
			if s := strings.TrimRight(strings.TrimSpace(d.decl), ";"); s != "" {
				parts = append(parts, s)
			}
		}
		if s := strings.TrimRight(strings.TrimSpace(existing), ";"); s != "" {
			parts = append(parts, s)
		}
		if len(parts) > 0 {
			el.SetAttr("style", strings.Join(parts, ";"))
		}
	}
}

func sanitize(root *goquery.Selection) {
	root.Find(unsafeElements).Remove()
	cleanNode := func(_ int, el *goquery.Selection) {
		if len(el.Nodes) == 0 {
			return
		}
		n := el.Nodes[0]
		kept := make([]xhtml.Attribute, 0, len(n.Attr))
		for _, attr := range n.Attr {
			name := strings.ToLower(attr.Key)
			norm := reCoverClean.ReplaceAllString(strings.TrimSpace(attr.Val), "")
			if strings.HasPrefix(name, "on") ||
				name == "srcdoc" || name == "srcset" || name == "contenteditable" || name == "autofocus" || name == "ping" ||
				((name == "href" || name == "xlink:href" || name == "src" || name == "data-src") && reDangerousHref.MatchString(norm)) ||
				(name == "style" && reDangerousCSS.MatchString(attr.Val)) {
				continue
			}
			kept = append(kept, attr)
		}
		n.Attr = kept
	}
	cleanNode(0, root)
	root.Find("*").Each(cleanNode)
}

func parseHTML(htmlPath, directory, markdown, summary, autoCover string, opts Options, enforceRoot bool) (*Bundle, error) {
	raw, err := os.ReadFile(htmlPath)
	if err != nil {
		return nil, fmt.Errorf("读取文章 HTML 失败：%w", err)
	}
	return parseHTMLContent(string(raw), htmlPath, directory, markdown, summary, autoCover, opts, enforceRoot)
}

func parseHTMLContent(rawHTML, sourcePath, directory, markdown, summary, autoCover string, opts Options, enforceRoot bool) (*Bundle, error) {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(rawHTML))
	if err != nil {
		return nil, fmt.Errorf("解析文章 HTML 失败：%w", err)
	}
	root, err := findArticleRoot(doc)
	if err != nil {
		return nil, err
	}

	mdTitle := ""
	if m := reMDTitle.FindStringSubmatch(markdown); m != nil {
		mdTitle = reMDUnescape.ReplaceAllString(m[1], "$1")
	}
	headTitle := compactText(doc.Find("head title").First().Text())
	title := compactText(opts.Title)
	if title == "" {
		title = compactText(firstNonEmpty(mdTitle, headTitle, root.Find("h1").First().Text()))
	}
	if title == "" {
		return nil, fmt.Errorf("文章缺少标题：%s（可通过 --title 指定）", sourcePath)
	}

	mdDigest := ""
	if m := reMDDigest.FindStringSubmatch(markdown); m != nil {
		mdDigest = m[1]
	}
	metaDesc, _ := doc.Find(`meta[name="description"]`).Attr("content")
	digest := compactText(firstNonEmpty(
		opts.Digest,
		summaryText(summary),
		metaDesc,
		doc.Find(".summary-card").First().Text(),
		mdDigest,
	))

	metaAuthor, _ := doc.Find(`meta[name="author"]`).Attr("content")
	author := compactText(firstNonEmpty(opts.Author, metaAuthor))

	inlineTemplateStyles(doc, root)
	root.Find(previewElements).Remove()

	if !root.Is("[data-wechat-draft-body]") {
		firstH1 := root.ChildrenFiltered("h1").First()
		if firstH1.Length() > 0 {
			h1Text := compactText(firstH1.Text())
			if h1Text == title || (headTitle != "" && h1Text == headTitle) {
				firstH1.Remove()
			}
		}
	}

	cover := opts.CoverPath
	coverExplicit := cover != ""
	if cover == "" {
		cover = autoCover
	}
	if cover != "" {
		firstImg := root.ChildrenFiltered("img").First()
		if firstImg.Length() > 0 && firstImg.PrevAll().Length() == 0 {
			if src, _ := firstImg.Attr("src"); reCoverSrc.MatchString(src) {
				firstImg.Remove()
			}
		}
	}

	sanitize(root)

	var imgErr error
	root.Find("img").EachWithBreak(func(_ int, el *goquery.Selection) bool {
		src, _ := el.Attr("data-src")
		src = strings.TrimSpace(src)
		if src == "" {
			src, _ = el.Attr("src")
			src = strings.TrimSpace(src)
		}
		if src == "" {
			imgErr = fmt.Errorf("正文图片缺少可用的 src")
			return false
		}
		if strings.HasPrefix(src, "//") {
			src = "https:" + src
		}
		if !reRasterDataURL.MatchString(src) && !reHTTPURL.MatchString(src) {
			if reScheme.MatchString(src) && !reFileScheme.MatchString(src) {
				imgErr = fmt.Errorf("正文图片需要来自本地文件、HTTP(S) 或受支持的内嵌栅格格式")
				return false
			}
			resolved, err := resolveLocalImage(directory, src, enforceRoot)
			if err != nil {
				imgErr = err
				return false
			}
			src = resolved
		}
		el.SetAttr("src", src)
		el.RemoveAttr("data-src")
		el.RemoveAttr("srcset")
		return true
	})
	if imgErr != nil {
		return nil, imgErr
	}

	bodyHTML, err := root.Html()
	if err != nil {
		return nil, err
	}
	bodyHTML = strings.TrimSpace(bodyHTML)

	styleAttr, _ := root.Attr("style")
	var inherited []string
	for _, s := range strings.Split(styleAttr, ";") {
		s = strings.TrimSpace(s)
		if reInheritedCSS.MatchString(s) {
			inherited = append(inherited, s)
		}
	}

	var finalHTML string
	switch {
	case root.Is("#wechat-content"):
		outer, err := goquery.OuterHtml(root)
		if err != nil {
			return nil, err
		}
		finalHTML = outer
	case len(inherited) > 0:
		finalHTML = fmt.Sprintf(`<section style="%s">%s</section>`, html.EscapeString(strings.Join(inherited, ";")), bodyHTML)
	default:
		finalHTML = bodyHTML
	}

	if compactText(root.Text()) == "" && root.Find("img").Length() == 0 {
		return nil, fmt.Errorf("文章正文为空：%s", sourcePath)
	}

	resolvedCover := ""
	if cover != "" {
		// Explicit --cover can live outside the article directory; auto-discovered cover stays within directory.
		cPath, err := resolveLocalImage(directory, cover, enforceRoot && !coverExplicit)
		if err != nil {
			return nil, err
		}
		resolvedCover = cPath
	}

	assetsRoot := ""
	if enforceRoot && !coverExplicit {
		assetsRoot = directory
	}

	return &Bundle{
		Title:      title,
		HTML:       finalHTML,
		CoverPath:  resolvedCover,
		Digest:     digest,
		Author:     author,
		AssetsRoot: assetsRoot,
	}, nil
}

// ReadDir parses a geek-wechat-article compatible directory.
func ReadDir(dir string, opts Options) (*Bundle, error) {
	directory, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, fmt.Errorf("文章目录不存在：%s", dir)
	}
	htmlPath := firstExisting(directory, htmlFiles)
	if htmlPath == "" {
		return nil, fmt.Errorf("没有找到文章 HTML：%s（%s）", directory, strings.Join(htmlFiles, "、"))
	}
	cover := firstExisting(directory, coverFiles)
	md := readOptional(filepath.Join(directory, "article.md"))
	summary := readOptional(filepath.Join(directory, "summary.txt"))
	return parseHTML(htmlPath, directory, md, summary, cover, opts, true)
}

// ReadFile parses a standalone HTML file (no directory convention required).
func ReadFile(htmlPath string, opts Options) (*Bundle, error) {
	abs, err := filepath.Abs(htmlPath)
	if err != nil {
		return nil, err
	}
	dir := filepath.Dir(abs)
	return parseHTML(abs, dir, "", "", "", opts, false)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func escapeMarkdown(s string) string {
	return reMDEscape.ReplaceAllString(s, `\$0`)
}

func asMarkdown(doc *goquery.Document, n *xhtml.Node, listDepth int) string {
	if n.Type == xhtml.TextNode {
		return escapeMarkdown(reSpaces.ReplaceAllString(n.Data, " "))
	}
	if n.Type != xhtml.ElementNode {
		return ""
	}
	el := doc.FindNodes(n)
	tag := strings.ToLower(n.Data)
	children := func(depth int) string {
		var b strings.Builder
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			b.WriteString(asMarkdown(doc, c, depth))
		}
		return b.String()
	}

	if m := reCoverMeta.FindStringSubmatch(tag); m != nil {
		level := int(m[1][0] - '0')
		return fmt.Sprintf("\n\n%s %s\n\n", strings.Repeat("#", level), strings.TrimSpace(children(listDepth)))
	}
	if tag == "pre" || tag == "code" {
		code := el.Text()
		longest := 0
		for _, run := range reBackticks.FindAllString(code, -1) {
			if len(run) > longest {
				longest = len(run)
			}
		}
		minFence := 1
		if tag == "pre" {
			minFence = 3
		}
		fence := strings.Repeat("`", max(minFence, longest+1))
		if tag == "pre" {
			return fmt.Sprintf("\n\n%s\n%s\n%s\n\n", fence, code, fence)
		}
		return fmt.Sprintf("%s %s %s", fence, code, fence)
	}
	switch tag {
	case "br":
		return "\n"
	case "hr":
		return "\n\n---\n\n"
	case "img", "a":
		destAttr := "src"
		if tag == "a" {
			destAttr = "href"
		}
		dest, _ := el.Attr(destAttr)
		var label string
		if tag == "a" {
			label = children(listDepth)
		} else {
			alt, ok := el.Attr("alt")
			if !ok {
				alt = "图片"
			}
			label = escapeMarkdown(alt)
		}
		if dest == "" || strings.HasPrefix(strings.ToLower(dest), "data:") || strings.HasPrefix(strings.ToLower(dest), "javascript:") {
			return label
		}
		cleanDest := strings.NewReplacer("<", "%3C", ">", "%3E", "\r", "%0D", "\n", "%0A").Replace(dest)
		prefix := ""
		if tag == "img" {
			prefix = "!"
		}
		return fmt.Sprintf("%s[%s](<%s>)", prefix, label, cleanDest)
	case "strong", "b":
		return "**" + children(listDepth) + "**"
	case "em", "i":
		return "*" + children(listDepth) + "*"
	case "blockquote":
		lines := strings.Split(strings.TrimSpace(children(listDepth)), "\n")
		for i, l := range lines {
			lines[i] = "> " + l
		}
		return "\n\n" + strings.Join(lines, "\n") + "\n\n"
	case "ul", "ol":
		var rows []string
		el.ChildrenFiltered("li").Each(func(i int, item *goquery.Selection) {
			marker := "-"
			if tag == "ol" {
				marker = fmt.Sprintf("%d.", i+1)
			}
			content := strings.TrimSpace(asMarkdown(doc, item.Nodes[0], listDepth+1))
			rows = append(rows, strings.Repeat("  ", listDepth)+marker+" "+content)
		})
		joined := strings.Join(rows, "\n")
		if listDepth > 0 {
			return "\n" + joined + "\n"
		}
		return "\n\n" + joined + "\n\n"
	case "p", "div", "section", "figcaption", "figure":
		return "\n\n" + strings.TrimSpace(children(listDepth)) + "\n\n"
	default:
		return children(listDepth)
	}
}

// WriteDir writes a pulled WeChat draft into a brand-new local directory as article.html + article.md.
func WriteDir(dir string, art *wechat.Article) (string, error) {
	target, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	title := compactText(art.Title)
	if title == "" {
		return "", fmt.Errorf("导出草稿需要标题和 HTML 正文")
	}
	doc, err := goquery.NewDocumentFromReader(strings.NewReader("<body>" + art.HTML + "</body>"))
	if err != nil {
		return "", err
	}
	body := doc.Find("body")
	sanitize(body)
	body.Find("img").Each(func(_ int, img *goquery.Selection) {
		src, _ := img.Attr("data-src")
		if src == "" {
			src, _ = img.Attr("src")
		}
		if reRasterDataURL.MatchString(src) || reHTTPURL.MatchString(src) || strings.HasPrefix(src, "//") {
			if strings.HasPrefix(src, "//") {
				src = "https:" + src
			}
			img.SetAttr("src", src)
		} else {
			img.RemoveAttr("src")
		}
		img.RemoveAttr("data-src")
	})

	var mdBuilder strings.Builder
	if len(body.Nodes) > 0 {
		for c := body.Nodes[0].FirstChild; c != nil; c = c.NextSibling {
			mdBuilder.WriteString(asMarkdown(doc, c, 0))
		}
	}
	mdBody := strings.TrimSpace(mdBuilder.String())

	var meta []string
	if art.Author != "" {
		meta = append(meta, fmt.Sprintf(`<meta name="author" content="%s">`, html.EscapeString(art.Author)))
	}
	if art.Digest != "" {
		meta = append(meta, fmt.Sprintf(`<meta name="description" content="%s">`, html.EscapeString(art.Digest)))
	}
	bodyHTML, err := body.Html()
	if err != nil {
		return "", err
	}
	fullHTML := fmt.Sprintf("<!doctype html>\n<html lang=\"zh-CN\"><head><meta charset=\"utf-8\"><title>%s</title>\n%s\n</head><body>\n<section data-wechat-draft-body>\n%s\n</section>\n</body></html>\n",
		html.EscapeString(title), strings.Join(meta, "\n"), strings.TrimSpace(bodyHTML))

	digestMD := ""
	if art.Digest != "" {
		digestMD = "\n\n> " + escapeMarkdown(compactText(art.Digest))
	}
	fullMD := fmt.Sprintf("# %s%s\n\n%s\n", escapeMarkdown(title), digestMD, mdBody)

	if err := os.Mkdir(target, 0o755); err != nil {
		return "", err
	}
	files := []struct {
		name string
		data string
	}{
		{"article.html", fullHTML},
		{"article.md", fullMD},
	}
	var created []string
	for _, f := range files {
		p := filepath.Join(target, f.name)
		fh, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err != nil {
			for _, c := range created {
				_ = os.Remove(c)
			}
			return "", err
		}
		_, werr := fh.WriteString(f.data)
		cerr := fh.Close()
		if werr != nil || cerr != nil {
			for _, c := range created {
				_ = os.Remove(c)
			}
			if werr != nil {
				return "", werr
			}
			return "", cerr
		}
		created = append(created, p)
	}
	return target, nil
}
