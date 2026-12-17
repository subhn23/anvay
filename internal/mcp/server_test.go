package mcp

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/subhn23/anvay/internal/config"
	"github.com/subhn23/anvay/internal/store"
)

func TestMCPServerInitializeListAndTools(t *testing.T) {
	repo := t.TempDir()
	st, err := store.Open(config.RepoDBPath(repo))
	if err != nil {
		// Create .anvay dir first
		cfg := config.DetectRepoConfig(repo)
		if err := config.SaveRepoConfig(repo, cfg); err != nil {
			t.Fatalf("SaveRepoConfig: %v", err)
		}
		st, err = store.Open(config.RepoDBPath(repo))
		if err != nil {
			t.Fatalf("Open store: %v", err)
		}
	}
	_ = st.Close()

	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"anvay_create_task","arguments":{"title":"Add MCP test","module":"mcp","priority":1}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"anvay_record_lesson","arguments":{"module":"mcp","task_id":"T-001","content":"Always validate JSON-RPC ids"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"anvay_next_task","arguments":{}}}`,
	}, "\n") + "\n"

	var out bytes.Buffer
	srv := NewServer(repo)
	if err := srv.Serve(strings.NewReader(input), &out); err != nil {
		t.Fatalf("Serve: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 5 {
		t.Fatalf("expected 5 responses (notification skipped), got %d:\n%s", len(lines), out.String())
	}

	var listResp struct {
		Result struct {
			Tools []toolDef `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[1]), &listResp); err != nil {
		t.Fatalf("parse tools/list: %v", err)
	}
	if len(listResp.Result.Tools) < 9 {
		t.Fatalf("expected >= 9 MCP tools, got %d", len(listResp.Result.Tools))
	}
	if !strings.Contains(lines[4], "Add MCP test") {
		t.Fatalf("expected next_task to return created task, got: %s", lines[4])
	}
}
