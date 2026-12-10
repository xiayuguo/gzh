package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/xiayuguo/gzh/internal/wechat"
)

// Profile stores credentials and optional proxy settings for one WeChat Official Account.
type Profile struct {
	AppID      string `json:"appId"`
	AppSecret  string `json:"appSecret"`
	APIBase    string `json:"apiBase,omitempty"`
	TokenURL   string `json:"tokenUrl,omitempty"`
	ProxyToken string `json:"proxyToken,omitempty"`
	HTTPProxy  string `json:"httpProxy,omitempty"`
}

// PublicProfile is a redacted view safe to print to stdout or return to an AI Agent.
type PublicProfile struct {
	Name          string `json:"name"`
	AppID         string `json:"appId"`
	Default       bool   `json:"default"`
	HasSecret     bool   `json:"hasSecret"`
	HasAPIBase    bool   `json:"hasApiBase,omitempty"`
	HasTokenURL   bool   `json:"hasTokenUrl,omitempty"`
	HasProxyToken bool   `json:"hasProxyToken,omitempty"`
	HasHTTPProxy  bool   `json:"hasHttpProxy,omitempty"`
}

// Store represents the JSON file on disk (~/.config/gzh/profiles.json).
type Store struct {
	Default  string             `json:"default,omitempty"`
	Profiles map[string]Profile `json:"profiles"`
}

// DefaultPath returns the config file path (GZH_CONFIG env or ~/.config/gzh/profiles.json).
func DefaultPath() (string, error) {
	if p := strings.TrimSpace(os.Getenv("GZH_CONFIG")); p != "" {
		return p, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "gzh", "profiles.json"), nil
}

// LoadStore reads profiles.json from path, returning an empty Store if it does not exist.
func LoadStore(path string) (*Store, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return &Store{Profiles: map[string]Profile{}}, nil
		}
		return nil, err
	}
	var st Store
	if err := json.Unmarshal(raw, &st); err != nil {
		return nil, fmt.Errorf("解析配置文件 %s 失败：%w", path, err)
	}
	if st.Profiles == nil {
		st.Profiles = map[string]Profile{}
	}
	return &st, nil
}

// UpdateStore serializes the entire read, modify, and write transaction across
// processes using the same config path. An interrupted process can leave the
// lock directory behind. Do not steal a lock from an active writer.
func UpdateStore(path string, update func(*Store) error) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	lockPath := path + ".lock"
	deadline := time.Now().Add(2 * time.Second)
	for {
		err := os.Mkdir(lockPath, 0o700)
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrExist) {
			return err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("账号配置被锁定：%s", lockPath)
		}
		time.Sleep(10 * time.Millisecond)
	}
	defer os.Remove(lockPath)

	st, err := LoadStore(path)
	if err != nil {
		return err
	}
	if err := update(st); err != nil {
		return err
	}
	return saveStore(path, st)
}

func saveStore(path string, st *Store) error {
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// ListPublic returns sorted redacted profile summaries.
func (s *Store) ListPublic() []PublicProfile {
	names := make([]string, 0, len(s.Profiles))
	for k := range s.Profiles {
		names = append(names, k)
	}
	sort.Strings(names)
	out := make([]PublicProfile, 0, len(names))
	for _, name := range names {
		p := s.Profiles[name]
		out = append(out, PublicProfile{
			Name:          name,
			AppID:         p.AppID,
			Default:       name == s.Default,
			HasSecret:     strings.TrimSpace(p.AppSecret) != "",
			HasAPIBase:    strings.TrimSpace(p.APIBase) != "",
			HasTokenURL:   strings.TrimSpace(p.TokenURL) != "",
			HasProxyToken: strings.TrimSpace(p.ProxyToken) != "",
			HasHTTPProxy:  strings.TrimSpace(p.HTTPProxy) != "",
		})
	}
	return out
}

// Resolve builds a wechat.Config using this priority:
//  1. Explicit profileName (or GZH_PROFILE env var) from profiles.json
//  2. WECHAT_APP_ID + WECHAT_APP_SECRET from lookup (env / .env)
//  3. Default profile in profiles.json
//
// Saved profiles inherit only actual process environment settings.
func Resolve(storePath, profileName string, lookup func(string) string) (wechat.Config, string, error) {
	trusted := wechat.ConfigFromEnv()
	selected := strings.TrimSpace(profileName)
	if selected == "" {
		selected = strings.TrimSpace(os.Getenv("GZH_PROFILE"))
	}

	if selected != "" {
		st, err := LoadStore(storePath)
		if err != nil {
			return wechat.Config{}, "", err
		}
		p, ok := st.Profiles[selected]
		if !ok {
			return wechat.Config{}, "", fmt.Errorf("未找到账号配置 profile %q（可用 gzh profile list 查看）", selected)
		}
		return mergeWithEnvDefaults(p, trusted), selected, nil
	}

	singleAccount := trusted
	if lookup != nil {
		singleAccount = wechat.ConfigFromLookup(lookup)
	}
	if singleAccount.AppID != "" && singleAccount.AppSecret != "" {
		return singleAccount, "", nil
	}

	st, err := LoadStore(storePath)
	if err != nil {
		return wechat.Config{}, "", err
	}
	if st.Default != "" {
		if p, ok := st.Profiles[st.Default]; ok {
			return mergeWithEnvDefaults(p, trusted), st.Default, nil
		}
	}

	return wechat.Config{}, "", errors.New("请配置 WECHAT_APP_ID 和 WECHAT_APP_SECRET，或使用 gzh profile set 添加公众号配置")
}

func mergeWithEnvDefaults(p Profile, envCfg wechat.Config) wechat.Config {
	cfg := wechat.Config{
		AppID:      strings.TrimSpace(p.AppID),
		AppSecret:  strings.TrimSpace(p.AppSecret),
		APIBase:    strings.TrimSpace(p.APIBase),
		TokenURL:   strings.TrimSpace(p.TokenURL),
		ProxyToken: strings.TrimSpace(p.ProxyToken),
		HTTPProxy:  strings.TrimSpace(p.HTTPProxy),
	}
	if cfg.APIBase == "" {
		cfg.APIBase = envCfg.APIBase
	}
	if cfg.TokenURL == "" {
		cfg.TokenURL = envCfg.TokenURL
	}
	if cfg.ProxyToken == "" {
		cfg.ProxyToken = envCfg.ProxyToken
	}
	if cfg.HTTPProxy == "" {
		cfg.HTTPProxy = envCfg.HTTPProxy
	}
	return cfg
}
