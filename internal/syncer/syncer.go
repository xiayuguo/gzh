package syncer

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/PuerkitoBio/goquery"

	"github.com/xiayuguo/gzh/internal/article"
	"github.com/xiayuguo/gzh/internal/wechat"
)

const (
	StateFileName = ".wechat-draft.json"
	LockFileName  = ".wechat-draft.lock"
)

var reStripSpace = regexp.MustCompile(`[\s\x{200b}\x{feff}]+`)

// Store is the subset of wechat.Client needed by syncer (enables unit testing with mocks).
type Store interface {
	Get(ctx context.Context, id string, index int) (*wechat.Article, error)
	Create(ctx context.Context, art *wechat.Article) (*wechat.DraftRef, error)
	Update(ctx context.Context, ref wechat.DraftRef, expected *wechat.Article, art *wechat.Article) (*wechat.DraftRef, error)
}

// State is persisted as .wechat-draft.json in synced article directories.
type State struct {
	Transport string `json:"transport"`
	Account   string `json:"account"`
	ID        string `json:"id,omitempty"`
	Index     int    `json:"index"`
	Status    string `json:"status"`
	Title     string `json:"title,omitempty"`
	Version   string `json:"version,omitempty"`
	Local     string `json:"local,omitempty"`
	CoverHash string `json:"coverHash,omitempty"`
}

func sha256JSON(v any) string {
	b, _ := json.Marshal(v)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func fileSHA256(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

func articleVersion(a *wechat.Article) string {
	artType := a.ArticleType
	if artType == "" {
		artType = "news"
	}
	return sha256JSON([]any{
		a.Title, a.HTML, a.Author, a.Digest,
		a.ThumbMediaID, a.CoverURL, a.ContentSourceURL,
		a.NeedOpenComment, a.OnlyFansCanComment,
		artType, a.CoverInfo, a.ProductInfo, a.ImageInfo,
	})
}

func bodySignature(rawHTML string) string {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader("<body>" + rawHTML + "</body>"))
	if err != nil {
		return sha256JSON(rawHTML)
	}
	body := doc.Find("body")
	body.Find("img.ProseMirror-separator, br.ProseMirror-trailingBreak").Remove()
	text := reStripSpace.ReplaceAllString(body.Text(), "")
	imgCount := body.Find("img").Length()
	var links []string
	body.Find("a[href]").Each(func(_ int, s *goquery.Selection) {
		href, _ := s.Attr("href")
		links = append(links, href)
	})
	return sha256JSON([]any{text, imgCount, links})
}

func localVersion(art *wechat.Article, coverHash string) (string, error) {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader("<body>" + art.HTML + "</body>"))
	if err != nil {
		return "", err
	}
	seen := map[string]bool{}
	var imgHashes []string
	var hashErr error
	doc.Find("img").EachWithBreak(func(_ int, s *goquery.Selection) bool {
		src, _ := s.Attr("src")
		if src != "" && filepath.IsAbs(src) && !seen[src] {
			seen[src] = true
			h, err := fileSHA256(src)
			if err != nil {
				hashErr = err
				return false
			}
			imgHashes = append(imgHashes, h)
		}
		return true
	})
	if hashErr != nil {
		return "", hashErr
	}
	return sha256JSON([]any{articleVersion(art), coverHash, imgHashes}), nil
}

func readState(dir string) (*State, error) {
	raw, err := os.ReadFile(filepath.Join(dir, StateFileName))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var st State
	if err := json.Unmarshal(raw, &st); err != nil {
		return nil, err
	}
	return &st, nil
}

func saveState(dir string, st *State) error {
	var randBytes [8]byte
	_, _ = rand.Read(randBytes[:])
	tmp := filepath.Join(dir, StateFileName+"."+hex.EncodeToString(randBytes[:]))
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	data = append(data, '\n')
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, StateFileName))
}

// Pull downloads a WeChat draft into a brand-new local directory and records .wechat-draft.json.
func Pull(ctx context.Context, store Store, account string, ref wechat.DraftRef, dir string) (*State, error) {
	art, err := store.Get(ctx, ref.ID, ref.Index)
	if err != nil {
		return nil, err
	}
	st := &State{
		Transport: "api",
		Account:   account,
		ID:        ref.ID,
		Index:     ref.Index,
		Status:    "synced",
		Version:   articleVersion(art),
	}
	if err := writePulledDir(dir, art, func(staged string) error {
		return saveState(staged, st)
	}); err != nil {
		return nil, err
	}
	return st, nil
}

func writePulledDir(dir string, art *wechat.Article, saveBinding func(string) error) error {
	target, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if err := checkPullDestination(target); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(filepath.Dir(target), ".gzh-pull-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)

	// WriteDir creates the final directory with its usual permissions inside the private stage.
	staged, err := article.WriteDir(filepath.Join(stage, "draft"), art)
	if err != nil {
		return err
	}
	if err := saveBinding(staged); err != nil {
		return err
	}
	if err := checkPullDestination(target); err != nil {
		return err
	}
	if err := os.Rename(staged, target); err != nil {
		// A competing pull may have published after the check above.
		if conflict := checkPullDestination(target); errors.Is(conflict, os.ErrExist) {
			return conflict
		}
		return err
	}
	return nil
}

func checkPullDestination(target string) error {
	_, err := os.Lstat(target)
	if err == nil {
		return &os.PathError{Op: "pull", Path: target, Err: os.ErrExist}
	}
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// PushDir pushes a local article directory, creating a draft once and updating in-place thereafter.
func PushDir(ctx context.Context, store Store, account, dir string, opts article.Options) (*State, error) {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	lockPath := filepath.Join(absDir, LockFileName)
	lockFile, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		if os.IsExist(err) {
			return nil, errors.New("此文章已有同步锁。请确认同步进程结束后再清理锁文件。")
		}
		return nil, err
	}
	defer func() {
		_ = lockFile.Close()
		_ = os.Remove(lockPath)
	}()

	prior, err := readState(absDir)
	if err != nil {
		return nil, err
	}
	if prior != nil && (prior.Transport != "api" || prior.Account != account) {
		return nil, errors.New("此目录已绑定其他公众号账号。请从目标账号 pull 到新目录。")
	}
	if prior != nil && prior.Status != "synced" {
		return nil, errors.New("先前的写入结果待核实。请 list/get 核对目标，再 pull 到新目录继续。")
	}

	bundle, err := article.ReadDir(absDir, opts)
	if err != nil {
		return nil, err
	}
	art := bundle.ToWeChat()

	coverHash := ""
	if art.CoverPath != "" {
		coverHash, err = fileSHA256(art.CoverPath)
		if err != nil {
			return nil, err
		}
	}
	localHash, err := localVersion(art, coverHash)
	if err != nil {
		return nil, err
	}

	var updateRef *wechat.DraftRef
	var expectedRemote *wechat.Article
	if prior != nil {
		updateRef = &wechat.DraftRef{ID: prior.ID, Index: prior.Index}
		remote, err := store.Get(ctx, prior.ID, prior.Index)
		if err != nil {
			return nil, err
		}
		expectedRemote = remote
		if articleVersion(remote) != prior.Version {
			return nil, errors.New("微信端草稿已变化。请 pull 到新目录并合并修改。")
		}
		if localHash == prior.Local {
			return prior, nil
		}
		if coverHash != "" && coverHash == prior.CoverHash {
			art.CoverPath = ""
		}
	}

	pending := &State{
		Transport: "api",
		Account:   account,
		Status:    "pending",
		Title:     art.Title,
	}
	if prior != nil {
		pending.ID = prior.ID
		pending.Index = prior.Index
		pending.Version = prior.Version
		pending.Local = prior.Local
		pending.CoverHash = prior.CoverHash
	}
	if err := saveState(absDir, pending); err != nil {
		return nil, err
	}

	var target *wechat.DraftRef
	if updateRef != nil {
		target, err = store.Update(ctx, *updateRef, expectedRemote, art)
	} else {
		target, err = store.Create(ctx, art)
	}
	if err != nil {
		var apiErr *wechat.APIError
		if errors.As(err, &apiErr) && apiErr.DraftUnchanged != nil && *apiErr.DraftUnchanged {
			if prior != nil {
				_ = saveState(absDir, prior)
			} else {
				_ = os.Remove(filepath.Join(absDir, StateFileName))
			}
			return nil, err
		}
		return nil, fmt.Errorf("草稿写入结果待核实，请检查草稿箱。%w", err)
	}

	if target == nil || target.ID == "" || target.Index < 0 {
		return nil, errors.New("写入尚未核实，请检查草稿箱后再继续。未取得已保存草稿的标识")
	}
	pending.ID = target.ID
	pending.Index = target.Index
	_ = saveState(absDir, pending)

	actual, err := store.Get(ctx, target.ID, target.Index)
	if err != nil {
		return nil, fmt.Errorf("写入尚未核实，请检查草稿箱后再继续。%w", err)
	}
	if actual.Title != art.Title || bodySignature(actual.HTML) != bodySignature(art.HTML) {
		return nil, errors.New("写入尚未核实，请检查草稿箱后再继续。回读标题、正文文字、图片数量或链接与提交内容不一致")
	}

	synced := &State{
		Transport: "api",
		Account:   account,
		ID:        target.ID,
		Index:     target.Index,
		Status:    "synced",
		Version:   articleVersion(actual),
		Local:     localHash,
		CoverHash: coverHash,
	}
	if err := saveState(absDir, synced); err != nil {
		return nil, err
	}
	return synced, nil
}

// PushFile pushes a standalone HTML file (no directory state file required).
// If ref is non-nil (id != ""), it updates that draft in-place; otherwise it creates a new draft.
func PushFile(ctx context.Context, store Store, account, htmlPath string, opts article.Options, ref *wechat.DraftRef) (*State, error) {
	bundle, err := article.ReadFile(htmlPath, opts)
	if err != nil {
		return nil, err
	}
	return pushBundle(ctx, store, account, bundle, ref)
}

// PushMarkdown renders a Markdown file with a WeChat theme and pushes it as a draft.
func PushMarkdown(ctx context.Context, store Store, account, mdPath string, opts article.Options, ref *wechat.DraftRef) (*State, error) {
	bundle, err := article.ReadMarkdown(mdPath, opts)
	if err != nil {
		return nil, err
	}
	return pushBundle(ctx, store, account, bundle, ref)
}

func pushBundle(ctx context.Context, store Store, account string, bundle *article.Bundle, ref *wechat.DraftRef) (*State, error) {
	art := bundle.ToWeChat()
	var target *wechat.DraftRef
	var err error
	if ref != nil && ref.ID != "" {
		target, err = store.Update(ctx, *ref, nil, art)
	} else {
		target, err = store.Create(ctx, art)
	}
	if err != nil {
		return nil, err
	}
	actual, err := store.Get(ctx, target.ID, target.Index)
	if err != nil {
		return nil, fmt.Errorf("写入尚未核实，请检查草稿箱后再继续。%w", err)
	}
	if actual.Title != art.Title || bodySignature(actual.HTML) != bodySignature(art.HTML) {
		return nil, errors.New("写入尚未核实，请检查草稿箱后再继续。回读标题、正文文字、图片数量或链接与提交内容不一致")
	}
	return &State{
		Transport: "api",
		Account:   account,
		ID:        target.ID,
		Index:     target.Index,
		Status:    "synced",
		Title:     actual.Title,
		Version:   articleVersion(actual),
	}, nil
}
