package dotenv

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLookupPrecedenceAndProcessIsolation(t *testing.T) {
	t.Setenv("GZH_TEST_DOTENV_PROCESS", "from-process")
	t.Setenv("GZH_TEST_DOTENV_EMPTY", "")
	for _, key := range []string{"GZH_TEST_DOTENV_LOCAL", "GZH_TEST_DOTENV_OTHER"} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	dir := t.TempDir()
	local, other := filepath.Join(dir, "local.env"), filepath.Join(dir, "other.env")
	if err := os.WriteFile(local, []byte(`# local settings
export GZH_TEST_DOTENV_LOCAL = "from-local"
GZH_TEST_DOTENV_LOCAL=duplicate
GZH_TEST_DOTENV_PROCESS=from-file
GZH_TEST_DOTENV_EMPTY=from-file
`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, []byte("GZH_TEST_DOTENV_LOCAL=from-other\nGZH_TEST_DOTENV_OTHER='from-other'\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	lookup, err := Lookup(local, filepath.Join(dir, "missing.env"), other)
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{
		"GZH_TEST_DOTENV_PROCESS": "from-process",
		"GZH_TEST_DOTENV_EMPTY":   "",
		"GZH_TEST_DOTENV_LOCAL":   "from-local",
		"GZH_TEST_DOTENV_OTHER":   "from-other",
	} {
		if got := lookup(key); got != want {
			t.Errorf("lookup(%q) = %q, want %q", key, got, want)
		}
	}
	if _, ok := os.LookupEnv("GZH_TEST_DOTENV_LOCAL"); ok {
		t.Fatal("reading .env modified the process environment")
	}
}
