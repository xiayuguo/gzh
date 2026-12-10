package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/xiayuguo/gzh/internal/config"
	"github.com/xiayuguo/gzh/internal/wechat"
)

func TestMCPStdioToolsListProfileAndError(t *testing.T) {
	var seenProfile string
	h := &Handler{
		Version: "0.1.0",
		ClientFactory: func(profile string) (*wechat.Client, string, error) {
			seenProfile = profile
			return nil, "", errors.New("missing credentials")
		},
		ProfileLister: func() ([]config.PublicProfile, error) {
			return []config.PublicProfile{{Name: "tech", AppID: "wx-tech", Default: true, HasSecret: true}}, nil
		},
	}

	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"profile_list","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"draft_list","arguments":{"profile":"tech"}}}`,
	}, "\n") + "\n"

	var out bytes.Buffer
	if err := h.ServeStdio(context.Background(), strings.NewReader(input), &out); err != nil {
		t.Fatalf("ServeStdio: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("expected 4 responses, got %d: %s", len(lines), out.String())
	}

	var listResp struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[1]), &listResp); err != nil {
		t.Fatalf("unmarshal tools/list: %v", err)
	}
	if len(listResp.Result.Tools) != 21 {
		t.Fatalf("expected 21 tools, got %d", len(listResp.Result.Tools))
	}

	if !strings.Contains(lines[2], "wx-tech") {
		t.Fatalf("expected profile_list to include wx-tech: %s", lines[2])
	}

	var callResp struct {
		Result struct {
			IsError bool `json:"isError"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[3]), &callResp); err != nil {
		t.Fatalf("unmarshal tools/call: %v", err)
	}
	if !callResp.Result.IsError || seenProfile != "tech" {
		t.Fatalf("expected isError=true and seenProfile=tech, got isError=%v seenProfile=%q", callResp.Result.IsError, seenProfile)
	}
}
