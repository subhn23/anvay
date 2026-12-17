package pipeline

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/subhn23/anvay/internal/config"
	"github.com/subhn23/anvay/internal/driver"
	"github.com/subhn23/anvay/internal/store"
)

type stubDriver struct {
	name    string
	onRun   func(req driver.Request) (driver.Result, error)
}

func (d *stubDriver) Name() string                      { return d.name }
func (d *stubDriver) UsesLocalOllama() bool             { return false }
func (d *stubDriver) UsesLocalOllamaFor(_ string) bool  { return false }
func (d *stubDriver) Available() (string, bool) {
	return "mock", true
}
func (d *stubDriver) Run(ctx context.Context, req driver.Request) (driver.Result, error) {
	return d.onRun(req)
}

func TestExecuteTaskFullSerialPipelineWithAuditRetry(t *testing.T) {
	repo := t.TempDir()
	cfg := config.DetectRepoConfig(repo)
	cfg.Git.IsolatedBranch = false
	cfg.Gates = config.GatesConfig{
		TypecheckCmd: "typecheck",
		TestCmd:      "test",
	}
	if err := config.SaveRepoConfig(repo, cfg); err != nil {
		t.Fatalf("SaveRepoConfig: %v", err)
	}

	st, err := store.Open(config.RepoDBPath(repo))
	if err != nil {
		t.Fatalf("Open store: %v", err)
	}
	defer st.Close()

	task, err := st.CreateTask(store.CreateTaskInput{
		Title:       "Flag extra args",
		Description: "Reject extra arguments in block command",
		Module:      "core",
	})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}

	var stages []string
	redDone := false
	greenRuns := 0
	auditRuns := 0

	eng := NewEngine(repo, cfg, st, filepath.Join(repo, "ollama.lock"), func(ev Event) {
		if ev.Kind == EventStageStarted {
			stages = append(stages, ev.Stage)
		}
	})

	eng.ResolveDriver = func(name string) (driver.Driver, error) {
		return &stubDriver{
			name: name,
			onRun: func(req driver.Request) (driver.Result, error) {
				switch {
				case strings.Contains(req.SystemPrompt, "software architect"):
					return driver.Result{Output: "# Contract\n- Reject extra args"}, nil
				case strings.Contains(req.SystemPrompt, "Test Agent"):
					redDone = true
					return driver.Result{Output: "wrote failing test"}, nil
				case strings.Contains(req.SystemPrompt, "Developer Agent"):
					greenRuns++
					return driver.Result{Output: "implemented fix"}, nil
				case strings.Contains(req.SystemPrompt, "Verifier & Security Auditor"):
					auditRuns++
					if auditRuns == 1 {
						return driver.Result{Output: `{"approved":false,"violations":["missing edge case"]}`}, nil
					}
					return driver.Result{Output: `{"approved":true,"violations":[]}`}, nil
				default:
					return driver.Result{Output: "feat(core): flag extra args"}, nil
				}
			},
		}, nil
	}

	eng.RunGate = func(ctx context.Context, repoPath, cmdLine string) (string, int, error) {
		if cmdLine == "test" && redDone && greenRuns == 0 {
			return "FAIL: expected error for extra arg", 1, os.ErrInvalid
		}
		return "PASS", 0, nil
	}

	if err := eng.ExecuteTask(context.Background(), task); err != nil {
		t.Fatalf("ExecuteTask: %v", err)
	}

	got, err := st.GetTask(task.ID)
	if err != nil {
		t.Fatalf("GetTask: %v", err)
	}
	if got.Status != store.StatusDone {
		t.Fatalf("expected StatusDone, got %s (blocked=%s)", got.Status, got.BlockedNote)
	}
	if auditRuns != 2 || greenRuns != 2 {
		t.Fatalf("expected 2 green & 2 audit runs due to 1 audit rejection, got green=%d audit=%d", greenRuns, auditRuns)
	}
	wantOrder := []string{"contract", "red", "green", "audit", "green", "audit"}
	if len(stages) != len(wantOrder) {
		t.Fatalf("expected stage sequence %v, got %v", wantOrder, stages)
	}
	for i := range wantOrder {
		if stages[i] != wantOrder[i] {
			t.Fatalf("stage[%d] = %s, want %s (full=%v)", i, stages[i], wantOrder[i], stages)
		}
	}
}

func TestRedGateRejectsVacuousPassingTest(t *testing.T) {
	repo := t.TempDir()
	cfg := config.DetectRepoConfig(repo)
	cfg.Git.IsolatedBranch = false
	cfg.Gates = config.GatesConfig{TestCmd: "test"}
	cfg.Stages.Red.MaxRetries = 2
	_ = config.SaveRepoConfig(repo, cfg)

	st, _ := store.Open(config.RepoDBPath(repo))
	defer st.Close()
	task, _ := st.CreateTask(store.CreateTaskInput{Title: "Vacuous test"})

	eng := NewEngine(repo, cfg, st, "", nil)
	eng.ResolveDriver = func(name string) (driver.Driver, error) {
		return &stubDriver{
			name: name,
			onRun: func(req driver.Request) (driver.Result, error) {
				return driver.Result{Output: "output"}, nil
			},
		}, nil
	}
	eng.RunGate = func(ctx context.Context, repoPath, cmdLine string) (string, int, error) {
		return "PASS", 0, nil // always passes -> invalid Red phase!
	}

	err := eng.ExecuteTask(context.Background(), task)
	if err == nil {
		t.Fatalf("expected task to block when red gate passes vacuously")
	}
	got, _ := st.GetTask(task.ID)
	if got.Status != store.StatusBlocked {
		t.Fatalf("expected StatusBlocked, got %s", got.Status)
	}
}
