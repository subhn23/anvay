package driver

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Request configures one isolated, stateless agent execution turn.
type Request struct {
	WorkDir      string
	Model        string
	SystemPrompt string
	Prompt       string
	Tools        []string
	NumCtx       int
	MaxTurns     int
	ReadOnly     bool
	Timeout      time.Duration
	OnOutput     func(line string)
}

// Result captures the outcome and output of an agent execution turn.
type Result struct {
	Output     string
	ExitCode   int
	Duration   time.Duration
	DriverName string
	Model      string
}

// Driver abstracts CLI coding harnesses (pi, omp, opencode, claude, agy).
type Driver interface {
	Name() string
	UsesLocalOllama() bool
	UsesLocalOllamaFor(model string) bool
	Available() (string, bool)
	Run(ctx context.Context, req Request) (Result, error)
}

// Resolve creates a Driver by name.
func Resolve(name string) (Driver, error) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "pi":
		return &PiDriver{}, nil
	case "omp":
		return &OmpDriver{}, nil
	case "opencode":
		return &OpenCodeDriver{}, nil
	case "claude":
		return &ClaudeDriver{}, nil
	case "agy":
		return &AgyDriver{}, nil
	default:
		return nil, fmt.Errorf("unknown driver %q (supported: pi, omp, opencode, claude, agy)", name)
	}
}

// FindBinary locates a CLI binary on PATH or common user bin locations (~/.local/bin, /opt/homebrew/bin, /usr/local/bin).
func FindBinary(name string) (string, bool) {
	if p, err := exec.LookPath(name); err == nil {
		return p, true
	}
	home, _ := os.UserHomeDir()
	candidates := []string{
		filepath.Join(home, ".local", "bin", name),
		filepath.Join(home, ".pi", "agent", "bin", name),
		filepath.Join("/opt/homebrew/bin", name),
		filepath.Join("/usr/local/bin", name),
	}
	for _, c := range candidates {
		if info, err := os.Stat(c); err == nil && !info.IsDir() {
			return c, true
		}
	}
	return "", false
}

// BuildChildEnv prepares PATH with common bin dirs so background launchd daemons find local tools.
func BuildChildEnv(extra map[string]string) []string {
	env := os.Environ()
	home, _ := os.UserHomeDir()
	extraPath := strings.Join([]string{
		filepath.Join(home, ".local", "bin"),
		filepath.Join(home, ".pi", "agent", "bin"),
		"/opt/homebrew/bin",
		"/usr/local/bin",
	}, string(os.PathListSeparator))

	updated := make([]string, 0, len(env)+len(extra)+1)
	pathSet := false
	for _, kv := range env {
		if strings.HasPrefix(kv, "PATH=") {
			updated = append(updated, "PATH="+extraPath+string(os.PathListSeparator)+strings.TrimPrefix(kv, "PATH="))
			pathSet = true
			continue
		}
		updated = append(updated, kv)
	}
	if !pathSet {
		updated = append(updated, "PATH="+extraPath+string(os.PathListSeparator)+"/usr/bin:/bin")
	}
	for k, v := range extra {
		updated = append(updated, k+"="+v)
	}
	return updated
}

func runStreamingCommand(ctx context.Context, bin string, args []string, workDir string, extraEnv map[string]string, onOutput func(string)) (string, int, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = workDir
	cmd.Env = BuildChildEnv(extraEnv)

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", -1, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return "", -1, err
	}

	if err := cmd.Start(); err != nil {
		return "", -1, err
	}

	var buf bytes.Buffer
	var mu sync.Mutex
	var wg sync.WaitGroup

	consume := func(r io.Reader) {
		defer wg.Done()
		scanner := bufio.NewScanner(r)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for scanner.Scan() {
			line := scanner.Text()
			mu.Lock()
			buf.WriteString(line)
			buf.WriteByte('\n')
			mu.Unlock()
			if onOutput != nil {
				onOutput(line)
			}
		}
	}

	wg.Add(2)
	go consume(stdout)
	go consume(stderr)
	wg.Wait()

	waitErr := cmd.Wait()
	exitCode := 0
	if waitErr != nil {
		if ee, ok := waitErr.(*exec.ExitError); ok {
			exitCode = ee.ExitCode()
		} else {
			exitCode = -1
		}
	}
	return strings.TrimSpace(buf.String()), exitCode, waitErr
}

// PiDriver invokes the pi coding agent in ephemeral non-interactive print mode.
type PiDriver struct{}

func (d *PiDriver) Name() string                      { return "pi" }
func (d *PiDriver) UsesLocalOllama() bool             { return true }
func (d *PiDriver) UsesLocalOllamaFor(m string) bool  { return isLikelyLocalModel(m, true) }
func (d *PiDriver) Available() (string, bool) {
	return FindBinary("pi")
}

func (d *PiDriver) Run(ctx context.Context, req Request) (Result, error) {
	bin, ok := d.Available()
	if !ok {
		return Result{DriverName: d.Name(), Model: req.Model}, fmt.Errorf("pi binary not found")
	}
	runCtx, cancel := withTimeout(ctx, req.Timeout)
	defer cancel()

	args := []string{"--no-session", "-p"}
	if req.Model != "" {
		args = append(args, "--model", req.Model)
	}
	if req.ReadOnly && len(req.Tools) == 0 {
		args = append(args, "--tools", "read,grep,find,ls")
	} else if len(req.Tools) > 0 {
		args = append(args, "--tools", strings.Join(req.Tools, ","))
	}
	if strings.TrimSpace(req.SystemPrompt) != "" {
		args = append(args, "--system-prompt", req.SystemPrompt)
	}
	args = append(args, req.Prompt)

	extraEnv := map[string]string{
		"OLLAMA_MAX_LOADED_MODELS": "1",
	}
	if req.NumCtx > 0 {
		extraEnv["OLLAMA_CONTEXT_LENGTH"] = fmt.Sprintf("%d", req.NumCtx)
	}

	start := time.Now()
	out, code, err := runStreamingCommand(runCtx, bin, args, req.WorkDir, extraEnv, req.OnOutput)
	return Result{
		Output:     out,
		ExitCode:   code,
		Duration:   time.Since(start),
		DriverName: d.Name(),
		Model:      req.Model,
	}, err
}

// OmpDriver invokes omp in ephemeral non-interactive print mode.
type OmpDriver struct{}

func (d *OmpDriver) Name() string                     { return "omp" }
func (d *OmpDriver) UsesLocalOllama() bool            { return true }
func (d *OmpDriver) UsesLocalOllamaFor(m string) bool { return isLikelyLocalModel(m, true) }
func (d *OmpDriver) Available() (string, bool) {
	return FindBinary("omp")
}

func (d *OmpDriver) Run(ctx context.Context, req Request) (Result, error) {
	bin, ok := d.Available()
	if !ok {
		return Result{DriverName: d.Name(), Model: req.Model}, fmt.Errorf("omp binary not found")
	}
	runCtx, cancel := withTimeout(ctx, req.Timeout)
	defer cancel()

	args := []string{"-p", "--no-session", "--mode=text"}
	if req.WorkDir != "" {
		args = append(args, "--cwd="+req.WorkDir)
	}
	if req.Model != "" {
		args = append(args, "--model="+req.Model)
	}
	if req.ReadOnly && len(req.Tools) == 0 {
		args = append(args, "--no-tools", "--tools=read,grep,find,ls")
	} else if len(req.Tools) > 0 {
		args = append(args, "--no-tools", "--tools="+strings.Join(req.Tools, ","))
	}
	if strings.TrimSpace(req.SystemPrompt) != "" {
		args = append(args, "--system-prompt="+req.SystemPrompt)
	}
	args = append(args, req.Prompt)

	extraEnv := map[string]string{
		"OLLAMA_MAX_LOADED_MODELS": "1",
	}
	if req.NumCtx > 0 {
		extraEnv["OLLAMA_CONTEXT_LENGTH"] = fmt.Sprintf("%d", req.NumCtx)
	}

	start := time.Now()
	out, code, err := runStreamingCommand(runCtx, bin, args, req.WorkDir, extraEnv, req.OnOutput)
	return Result{
		Output:     out,
		ExitCode:   code,
		Duration:   time.Since(start),
		DriverName: d.Name(),
		Model:      req.Model,
	}, err
}

// OpenCodeDriver invokes opencode run headlessly in isolated archived mode.
type OpenCodeDriver struct{}

func (d *OpenCodeDriver) Name() string          { return "opencode" }
func (d *OpenCodeDriver) UsesLocalOllama() bool { return false }
func (d *OpenCodeDriver) UsesLocalOllamaFor(m string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(m)), "ollama/")
}
func (d *OpenCodeDriver) Available() (string, bool) {
	return FindBinary("opencode")
}

func (d *OpenCodeDriver) Run(ctx context.Context, req Request) (Result, error) {
	bin, ok := d.Available()
	if !ok {
		return Result{DriverName: d.Name(), Model: req.Model}, fmt.Errorf("opencode binary not found")
	}
	runCtx, cancel := withTimeout(ctx, req.Timeout)
	defer cancel()

	args := []string{"run", "--standalone", "--archived", "--auto", "--format", "json"}
	if req.Model != "" {
		args = append(args, "--model", req.Model)
	}
	prompt := req.Prompt
	if strings.TrimSpace(req.SystemPrompt) != "" {
		prompt = req.SystemPrompt + "\n\n" + prompt
	}
	if req.ReadOnly {
		prompt = "[READ-ONLY CONSTRAINT: Do not modify, create, or delete any files.]\n\n" + prompt
	}
	args = append(args, prompt)

	extraEnv := map[string]string{}
	if d.UsesLocalOllamaFor(req.Model) {
		extraEnv["OLLAMA_MAX_LOADED_MODELS"] = "1"
		if req.NumCtx > 0 {
			extraEnv["OLLAMA_CONTEXT_LENGTH"] = fmt.Sprintf("%d", req.NumCtx)
		}
	}

	start := time.Now()
	out, code, err := runStreamingCommand(runCtx, bin, args, req.WorkDir, extraEnv, req.OnOutput)
	return Result{
		Output:     extractOpenCodeJSONL(out),
		ExitCode:   code,
		Duration:   time.Since(start),
		DriverName: d.Name(),
		Model:      req.Model,
	}, err
}

// ClaudeDriver invokes Claude Code CLI headlessly.
type ClaudeDriver struct{}

func (d *ClaudeDriver) Name() string                     { return "claude" }
func (d *ClaudeDriver) UsesLocalOllama() bool            { return false }
func (d *ClaudeDriver) UsesLocalOllamaFor(_ string) bool { return false }
func (d *ClaudeDriver) Available() (string, bool) {
	return FindBinary("claude")
}

func (d *ClaudeDriver) Run(ctx context.Context, req Request) (Result, error) {
	bin, ok := d.Available()
	if !ok {
		return Result{DriverName: d.Name(), Model: req.Model}, fmt.Errorf("claude binary not found")
	}
	runCtx, cancel := withTimeout(ctx, req.Timeout)
	defer cancel()

	args := []string{"-p", req.Prompt, "--output-format", "json"}
	if req.Model != "" {
		args = append(args, "--model", req.Model)
	}
	if req.MaxTurns > 0 {
		args = append(args, "--max-turns", fmt.Sprintf("%d", req.MaxTurns))
	} else {
		args = append(args, "--max-turns", "12")
	}
	if req.ReadOnly {
		args = append(args, "--allowedTools", "Read,Grep,Glob")
	} else {
		args = append(args, "--allowedTools", "Read,Edit,Write,Grep,Glob,Bash")
	}
	if strings.TrimSpace(req.SystemPrompt) != "" {
		args = append(args, "--system-prompt", req.SystemPrompt)
	}

	start := time.Now()
	out, code, err := runStreamingCommand(runCtx, bin, args, req.WorkDir, nil, req.OnOutput)
	return Result{
		Output:     extractJSONText(out),
		ExitCode:   code,
		Duration:   time.Since(start),
		DriverName: d.Name(),
		Model:      req.Model,
	}, err
}

// AgyDriver invokes Antigravity CLI headlessly.
type AgyDriver struct{}

func (d *AgyDriver) Name() string                     { return "agy" }
func (d *AgyDriver) UsesLocalOllama() bool            { return false }
func (d *AgyDriver) UsesLocalOllamaFor(_ string) bool { return false }
func (d *AgyDriver) Available() (string, bool) {
	return FindBinary("agy")
}

func (d *AgyDriver) Run(ctx context.Context, req Request) (Result, error) {
	bin, ok := d.Available()
	if !ok {
		return Result{DriverName: d.Name(), Model: req.Model}, fmt.Errorf("agy binary not found")
	}
	runCtx, cancel := withTimeout(ctx, req.Timeout)
	defer cancel()

	prompt := req.Prompt
	if strings.TrimSpace(req.SystemPrompt) != "" {
		prompt = req.SystemPrompt + "\n\n" + prompt
	}
	args := []string{"-p", prompt, "--output-format", "json"}
	if !req.ReadOnly {
		args = append(args, "--dangerously-skip-permissions")
	}

	start := time.Now()
	out, code, err := runStreamingCommand(runCtx, bin, args, req.WorkDir, nil, req.OnOutput)
	return Result{
		Output:     extractJSONText(out),
		ExitCode:   code,
		Duration:   time.Since(start),
		DriverName: d.Name(),
		Model:      req.Model,
	}, err
}

func withTimeout(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	if d <= 0 {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, d)
}

func extractJSONText(raw string) string {
	var payload map[string]any
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		return raw
	}
	for _, k := range []string{"result", "response", "text", "content", "output"} {
		if v, ok := payload[k].(string); ok && strings.TrimSpace(v) != "" {
			return v
		}
	}
	return raw
}

func extractOpenCodeJSONL(raw string) string {
	var parts []string
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || !strings.HasPrefix(line, "{") {
			continue
		}
		var ev map[string]any
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			continue
		}
		if part, ok := ev["part"].(map[string]any); ok {
			if txt, ok := part["text"].(string); ok && txt != "" {
				parts = append(parts, txt)
				continue
			}
		}
		for _, k := range []string{"text", "delta", "content", "result", "response"} {
			if txt, ok := ev[k].(string); ok && txt != "" {
				parts = append(parts, txt)
				break
			}
		}
	}
	if len(parts) > 0 {
		return strings.Join(parts, "")
	}
	return extractJSONText(raw)
}

func isLikelyLocalModel(model string, defaultLocal bool) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	if m == "" {
		return defaultLocal
	}
	if strings.HasPrefix(m, "anthropic/") || strings.HasPrefix(m, "openai/") || strings.HasPrefix(m, "google/") || strings.HasPrefix(m, "openrouter/") {
		return false
	}
	return true
}
