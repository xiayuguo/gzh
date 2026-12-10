package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestListPublicHidesEndpointCredentials(t *testing.T) {
	st := &Store{Profiles: map[string]Profile{
		"main": {
			AppID:      "wx-main",
			AppSecret:  "app-secret-value",
			ProxyToken: "proxy-token-value",
			TokenURL:   "https://relay.invalid/stable-token?key=query-key-value",
			APIBase:    "https://user:base-password@relay.invalid",
			HTTPProxy:  "http://user:proxy-password@proxy.invalid:8080",
		},
	}}
	raw, err := json.Marshal(st.ListPublic())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"appId":"wx-main"`) {
		t.Fatal("public profile lost its account identifier")
	}
	for _, value := range []string{"app-secret-value", "proxy-token-value", "query-key-value", "base-password", "proxy-password"} {
		if strings.Contains(string(raw), value) {
			t.Fatal("public profile exposes a credential")
		}
	}
	profile := st.ListPublic()[0]
	if !profile.HasAPIBase || !profile.HasTokenURL || !profile.HasHTTPProxy || !profile.HasProxyToken {
		t.Fatal("public profile should say which proxy settings are configured")
	}
}

func TestStoreSavePermissionsListAndResolvePriority(t *testing.T) {
	t.Setenv("WECHAT_APP_ID", "")
	t.Setenv("WECHAT_APP_SECRET", "")
	t.Setenv("GZH_PROFILE", "")
	t.Setenv("WECHAT_TOKEN_URL", "https://shared-relay.example.com/token")

	storePath := filepath.Join(t.TempDir(), "gzh", "profiles.json")
	st := &Store{
		Default: "main",
		Profiles: map[string]Profile{
			"main": {AppID: "wx-main", AppSecret: "secret-main"},
			"tech": {AppID: "wx-tech", AppSecret: "secret-tech", TokenURL: "https://tech-relay.example.com/token"},
		},
	}
	if err := UpdateStore(storePath, func(existing *Store) error {
		*existing = *st
		return nil
	}); err != nil {
		t.Fatalf("UpdateStore: %v", err)
	}

	info, err := os.Stat(storePath)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if perm := info.Mode().Perm(); runtime.GOOS != "windows" && perm != 0o600 {
		t.Fatalf("expected 0600 file permissions, got %o", perm)
	}

	loaded, err := LoadStore(storePath)
	if err != nil {
		t.Fatalf("LoadStore: %v", err)
	}
	pub := loaded.ListPublic()
	if len(pub) != 2 || pub[0].Name != "main" || !pub[0].Default || !pub[0].HasSecret {
		t.Fatalf("unexpected ListPublic: %+v", pub)
	}

	// 1. Default profile used when no env credentials and no --profile.
	cfg, name, err := Resolve(storePath, "", nil)
	if err != nil || name != "main" || cfg.AppID != "wx-main" || cfg.TokenURL != "https://shared-relay.example.com/token" {
		t.Fatalf("expected default profile with shared env relay, got name=%q cfg=%+v err=%v", name, cfg, err)
	}

	// 2. Explicit profile overrides everything and uses its own TokenURL.
	t.Setenv("WECHAT_APP_ID", "wx-env")
	t.Setenv("WECHAT_APP_SECRET", "secret-env")
	cfg, name, err = Resolve(storePath, "tech", nil)
	if err != nil || name != "tech" || cfg.AppID != "wx-tech" || cfg.TokenURL != "https://tech-relay.example.com/token" {
		t.Fatalf("expected explicit tech profile, got name=%q cfg=%+v err=%v", name, cfg, err)
	}

	// 3. Env credentials win over default profile when --profile is omitted.
	cfg, name, err = Resolve(storePath, "", nil)
	if err != nil || name != "" || cfg.AppID != "wx-env" {
		t.Fatalf("expected env credentials, got name=%q cfg=%+v err=%v", name, cfg, err)
	}

	// 4. Unknown profile returns clear error.
	_, _, err = Resolve(storePath, "nonexistent", nil)
	if err == nil || !strings.Contains(err.Error(), "未找到账号配置") {
		t.Fatalf("expected missing profile error, got %v", err)
	}
}

func TestResolveIsolatesSavedProfilesFromDotenvLookup(t *testing.T) {
	for _, name := range []string{
		"GZH_PROFILE", "WECHAT_APP_ID", "WECHAT_APP_SECRET", "WECHAT_API_BASE",
		"WECHAT_TOKEN_URL", "WECHAT_PROXY_TOKEN", "WECHAT_HTTP_PROXY",
	} {
		t.Setenv(name, "")
	}
	storePath := filepath.Join(t.TempDir(), "profiles.json")
	if err := UpdateStore(storePath, func(st *Store) error {
		st.Default = "main"
		st.Profiles["main"] = Profile{AppID: "wx-main", AppSecret: "stored-secret"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	local := map[string]string{
		"GZH_PROFILE":        "unknown",
		"WECHAT_API_BASE":    "https://local.invalid",
		"WECHAT_TOKEN_URL":   "https://local.invalid/token",
		"WECHAT_PROXY_TOKEN": "test-proxy-token",
		"WECHAT_HTTP_PROXY":  "http://local.invalid:8080",
	}
	lookup := func(name string) string { return local[name] }
	for _, selection := range []string{"", "main"} {
		cfg, name, err := Resolve(storePath, selection, lookup)
		if err != nil || name != "main" || cfg.AppID != "wx-main" {
			t.Fatalf("selected %q with app %q and error %v", name, cfg.AppID, err)
		}
		if cfg.APIBase != "" || cfg.TokenURL != "" || cfg.ProxyToken != "" || cfg.HTTPProxy != "" {
			t.Fatal("saved profile imported proxy settings from .env")
		}
	}
	local["WECHAT_APP_ID"], local["WECHAT_APP_SECRET"] = "wx-local", "local-secret"
	cfg, name, err := Resolve(storePath, "", lookup)
	if err != nil || name != "" || cfg.AppID != "wx-local" || cfg.TokenURL != local["WECHAT_TOKEN_URL"] {
		t.Fatalf("expected single-account credentials and relay, selected %q with app %q and error %v", name, cfg.AppID, err)
	}
}

func TestUpdateStoreConcurrentUpdatesAndRollback(t *testing.T) {
	storePath := filepath.Join(t.TempDir(), "profiles.json")
	const writers = 12
	start := make(chan struct{})
	results := make(chan error, writers)
	for i := range writers {
		go func() {
			<-start
			results <- UpdateStore(storePath, func(st *Store) error {
				st.Profiles[fmt.Sprint(i)] = Profile{AppID: "wx-test", AppSecret: "test-secret"}
				return nil
			})
		}()
	}
	close(start)
	for range writers {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	updateErr := errors.New("test abort")
	err := UpdateStore(storePath, func(st *Store) error {
		st.Default = "discarded"
		return updateErr
	})
	if !errors.Is(err, updateErr) {
		t.Fatalf("expected callback error, got %v", err)
	}
	stored, err := LoadStore(storePath)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.Profiles) != writers || stored.Default != "" {
		t.Fatalf("stored %d of %d profiles and default %q", len(stored.Profiles), writers, stored.Default)
	}
	entries, err := os.ReadDir(filepath.Dir(storePath))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "profiles.json" {
		t.Fatalf("unexpected files after updates: %v", entries)
	}
}
