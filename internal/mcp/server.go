package mcp

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/subhn23/anvay/internal/config"
	"github.com/subhn23/anvay/internal/ctxbudget"
	"github.com/subhn23/anvay/internal/daemon"
	"github.com/subhn23/anvay/internal/store"
)

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type toolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

// Server implements a lightweight stdio MCP server for pi, omp, opencode, claude, and agy.
type Server struct {
	RepoPath string
}

func NewServer(repoPath string) *Server {
	abs, err := filepath.Abs(repoPath)
	if err == nil {
		repoPath = abs
	}
	return &Server{RepoPath: repoPath}
}

func (s *Server) Serve(in io.Reader, out io.Writer) error {
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)

	writeResp := func(resp rpcResponse) error {
		resp.JSONRPC = "2.0"
		b, err := json.Marshal(resp)
		if err != nil {
			return err
		}
		_, err = out.Write(append(b, '\n'))
		return err
	}

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var req rpcRequest
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			_ = writeResp(rpcResponse{Error: &rpcError{Code: -32700, Message: "parse error: " + err.Error()}})
			continue
		}
		// Notifications have no ID and expect no reply.
		if len(req.ID) == 0 || string(req.ID) == "null" {
			continue
		}

		res, rpcErr := s.handle(req.Method, req.Params)
		resp := rpcResponse{ID: req.ID, Result: res, Error: rpcErr}
		if err := writeResp(resp); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func (s *Server) handle(method string, params json.RawMessage) (any, *rpcError) {
	switch method {
	case "initialize":
		return map[string]any{
			"protocolVersion": "2024-11-05",
			"capabilities": map[string]any{
				"tools": map[string]any{},
			},
			"serverInfo": map[string]any{
				"name":    "anvay",
				"version": "0.1.0",
			},
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": allTools()}, nil
	case "tools/call":
		var call struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(params, &call); err != nil {
			return nil, &rpcError{Code: -32602, Message: "invalid params: " + err.Error()}
		}
		text, isErr := s.callTool(call.Name, call.Arguments)
		return map[string]any{
			"content": []map[string]any{
				{"type": "text", "text": text},
			},
			"isError": isErr,
		}, nil
	default:
		return nil, &rpcError{Code: -32601, Message: "method not found: " + method}
	}
}

func (s *Server) callTool(name string, args map[string]any) (string, bool) {
	switch name {
	case "anvay_list_tasks":
		st, err := store.Open(config.RepoDBPath(s.RepoPath))
		if err != nil {
			return err.Error(), true
		}
		defer st.Close()
		status := strArg(args, "status", "all")
		tasks, err := st.ListTasks(status)
		if err != nil {
			return err.Error(), true
		}
		return mustPrettyJSON(tasks), false

	case "anvay_next_task":
		st, err := store.Open(config.RepoDBPath(s.RepoPath))
		if err != nil {
			return err.Error(), true
		}
		defer st.Close()
		t, err := st.NextReadyTask()
		if err != nil {
			return err.Error(), true
		}
		if t == nil {
			return `{"task": null}`, false
		}
		contract := ""
		if cData, err := os.ReadFile(filepath.Join(config.ContractsDir(s.RepoPath), t.ID+".md")); err == nil {
			contract = string(cData)
		}
		return mustPrettyJSON(map[string]any{"task": t, "contract": contract}), false

	case "anvay_create_task":
		st, err := store.Open(config.RepoDBPath(s.RepoPath))
		if err != nil {
			return err.Error(), true
		}
		defer st.Close()
		t, err := st.CreateTask(store.CreateTaskInput{
			Title:       strArg(args, "title", ""),
			Module:      strArg(args, "module", ""),
			Description: strArg(args, "description", ""),
			Priority:    intArg(args, "priority", 10),
			TargetFiles: sliceArg(args, "target_files"),
			TestFiles:   sliceArg(args, "test_files"),
			DependsOn:   sliceArg(args, "depends_on"),
			Driver:      strArg(args, "driver", ""),
		})
		if err != nil {
			return err.Error(), true
		}
		return mustPrettyJSON(t), false

	case "anvay_update_task":
		st, err := store.Open(config.RepoDBPath(s.RepoPath))
		if err != nil {
			return err.Error(), true
		}
		defer st.Close()
		id := strArg(args, "id", "")
		action := strArg(args, "action", "")
		switch action {
		case "note":
			err = st.AppendTaskNote(id, strArg(args, "note", ""))
		case "block":
			err = st.BlockTask(id, strArg(args, "note", "blocked via MCP"))
		case "unblock":
			err = st.ReopenTask(id)
		case "close":
			err = st.CompleteTask(id, strArg(args, "sha", "mcp"))
		default:
			return fmt.Sprintf("unknown action %q", action), true
		}
		if err != nil {
			return err.Error(), true
		}
		return fmt.Sprintf(`{"ok":true,"id":%q,"action":%q}`, id, action), false

	case "anvay_get_contract":
		id := strArg(args, "task_id", "")
		p := filepath.Join(config.ContractsDir(s.RepoPath), id+".md")
		data, err := os.ReadFile(p)
		if err != nil {
			return err.Error(), true
		}
		return string(data), false

	case "anvay_save_contract":
		id := strArg(args, "task_id", "")
		content := strArg(args, "content", "")
		if id == "" || strings.TrimSpace(content) == "" {
			return "task_id and content are required", true
		}
		dir := config.ContractsDir(s.RepoPath)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err.Error(), true
		}
		p := filepath.Join(dir, id+".md")
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			return err.Error(), true
		}
		return fmt.Sprintf("Saved contract to %s", p), false

	case "anvay_record_lesson":
		st, err := store.Open(config.RepoDBPath(s.RepoPath))
		if err != nil {
			return err.Error(), true
		}
		defer st.Close()
		l, err := st.AddLesson(strArg(args, "module", ""), strArg(args, "task_id", ""), strArg(args, "content", ""))
		if err != nil {
			return err.Error(), true
		}
		return mustPrettyJSON(l), false

	case "anvay_list_lessons":
		st, err := store.Open(config.RepoDBPath(s.RepoPath))
		if err != nil {
			return err.Error(), true
		}
		defer st.Close()
		lessons, err := st.ListLessons(strArg(args, "module", ""), intArg(args, "limit", 15))
		if err != nil {
			return err.Error(), true
		}
		return mustPrettyJSON(lessons), false

	case "anvay_compress_output":
		text := strArg(args, "text", "")
		maxTok := intArg(args, "max_tokens", 1500)
		out, saved := ctxbudget.CompressOutput(text, maxTok)
		return mustPrettyJSON(map[string]any{"compressed": out, "saved_tokens": saved}), false

	case "anvay_status":
		c, err := daemon.NewClient("")
		if err != nil {
			return err.Error(), true
		}
		if !c.IsRunning() {
			return `{"running":false}`, false
		}
		snap, err := c.Status()
		if err != nil {
			return err.Error(), true
		}
		return mustPrettyJSON(snap), false

	default:
		return "unknown tool: " + name, true
	}
}

func allTools() []toolDef {
	return []toolDef{
		{
			Name:        "anvay_list_tasks",
			Description: "List queued tasks in .anvay/tasks.db filtered by status.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"status": map[string]any{"type": "string", "description": "open | in_progress | done | blocked | all"},
				},
			},
		},
		{
			Name:        "anvay_next_task",
			Description: "Get the next unblocked task and its locked contract.",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			Name:        "anvay_create_task",
			Description: "Create a new modular task in the project's queue.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"title"},
				"properties": map[string]any{
					"title":        map[string]any{"type": "string"},
					"module":       map[string]any{"type": "string"},
					"description":  map[string]any{"type": "string"},
					"priority":     map[string]any{"type": "integer"},
					"target_files": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"test_files":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"depends_on":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"driver":       map[string]any{"type": "string", "description": "pi | omp | opencode | claude | agy"},
				},
			},
		},
		{
			Name:        "anvay_update_task",
			Description: "Add a handover note, block, unblock, or close a task.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"id", "action"},
				"properties": map[string]any{
					"id":     map[string]any{"type": "string"},
					"action": map[string]any{"type": "string", "enum": []string{"note", "block", "unblock", "close"}},
					"note":   map[string]any{"type": "string"},
					"sha":    map[string]any{"type": "string"},
				},
			},
		},
		{
			Name:        "anvay_get_contract",
			Description: "Read the locked contract markdown for a task.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"task_id"},
				"properties": map[string]any{
					"task_id": map[string]any{"type": "string"},
				},
			},
		},
		{
			Name:        "anvay_save_contract",
			Description: "Write or lock the contract markdown for a task.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"task_id", "content"},
				"properties": map[string]any{
					"task_id": map[string]any{"type": "string"},
					"content": map[string]any{"type": "string"},
				},
			},
		},
		{
			Name:        "anvay_record_lesson",
			Description: "Capture a reusable lesson or pitfall for a module so future isolated sessions receive it.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"content"},
				"properties": map[string]any{
					"module":  map[string]any{"type": "string"},
					"task_id": map[string]any{"type": "string"},
					"content": map[string]any{"type": "string"},
				},
			},
		},
		{
			Name:        "anvay_list_lessons",
			Description: "Read captured lessons for a module (or all modules).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"module": map[string]any{"type": "string"},
					"limit":  map[string]any{"type": "integer"},
				},
			},
		},
		{
			Name:        "anvay_compress_output",
			Description: "Deterministically compress noisy build/test logs to fit tiny context budgets.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"text"},
				"properties": map[string]any{
					"text":       map[string]any{"type": "string"},
					"max_tokens": map[string]any{"type": "integer"},
				},
			},
		},
		{
			Name:        "anvay_status",
			Description: "Inspect the background anvay daemon and Ollama hardware lock state.",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		},
	}
}

func strArg(m map[string]any, key, def string) string {
	if v, ok := m[key].(string); ok {
		return v
	}
	return def
}

func intArg(m map[string]any, key string, def int) int {
	if v, ok := m[key].(float64); ok {
		return int(v)
	}
	return def
}

func sliceArg(m map[string]any, key string) []string {
	raw, ok := m[key].([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
			out = append(out, s)
		}
	}
	return out
}

func mustPrettyJSON(v any) string {
	b, _ := json.MarshalIndent(v, "", "  ")
	return string(b)
}
