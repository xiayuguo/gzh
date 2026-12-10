package dotenv

import (
	"bufio"
	"errors"
	"os"
	"strings"
)

// Lookup reads KEY=VALUE pairs without changing the process environment. The
// environment takes precedence, followed by the files in the given order.
// Missing files are ignored. On read errors, the lookup still contains the
// values that were read successfully.
func Lookup(paths ...string) (func(string) string, error) {
	values := make(map[string]string)
	var readErr error
	for _, path := range paths {
		readErr = errors.Join(readErr, read(path, values))
	}
	return func(key string) string {
		if value, ok := os.LookupEnv(key); ok {
			return value
		}
		return values[key]
	}, readErr
}

func read(path string, values map[string]string) error {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		if _, exists := values[key]; exists {
			continue
		}
		val = strings.TrimSpace(val)
		if len(val) >= 2 && ((val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'')) {
			val = val[1 : len(val)-1]
		}
		values[key] = val
	}
	return scanner.Err()
}
