package pipeline

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/subhn23/anvay/internal/config"
	"github.com/subhn23/anvay/internal/ctxbudget"
	"github.com/subhn23/anvay/internal/driver"
	"github.com/subhn23/anvay/internal/gitops"
	"github.com/subhn23/anvay/internal/lock"
	"github.com/subhn23/anvay/internal/store"
)

// EventKind identifies live pipeline notifications streamed to the daemon/TUI.
type EventKind string

const (
	EventTaskStarted   EventKind = "task_started"
	EventStageStarted  EventKind = "stage_started"
	EventStageOutput   EventKind = "stage_output"
	EventGateResult    EventKind = "gate_result"
	EventStageFinished EventKind = "stage_finished"
	EventTaskDone      EventKind = "task_done"
	EventTaskBlocked   EventKind = "task_blocked"
)

type Event struct {
	Kind    EventKind `json:"kind"`
	Time    time.Time `json:"time"`
	Project string    `json:"project"`
	TaskID  string    `json:"task_id"`
	Stage   string    `json:"stage,omitempty"`
	Driver  string    `json:"driver,omitempty"`
	Model   string    `json:"model,omitempty"`
	Outcome string    `json:"outcome,omitempty"`
	Message string    `json:"message"`
}

// DriverResolver resolves a driver name into a Driver implementation.
type DriverResolver func(name string) (driver.Driver, error)

// GateRunner runs a shell command gate in repoPath and returns output, exit code, error.
type GateRunner func(ctx context.Context, repoPath, cmdLine string) (string, int, error)

// Engine executes a task through the serial role-isolated TDD pipeline:
// Contract -> Red -> Green -> Audit -> Commit.
type Engine struct {
	RepoPath       string
	Config         *config.RepoConfig
	Store          *store.Store
	LockPath       string
	ResolveDriver  DriverResolver
	RunGate        GateRunner
	Emit           func(Event)
}

func NewEngine(repoPath string, cfg *config.RepoConfig, st *store.Store, lockPath string, emit func(Event)) *Engine {
	return &Engine{
		RepoPath:      repoPath,
		Config:        cfg,
		Store:         st,
		LockPath:      lockPath,
		ResolveDriver: driver.Resolve,
		RunGate:       defaultGateRunner,
		Emit:          emit,
	}
}

func (e *Engine) emit(ev Event) {
	ev.Time = time.Now().UTC()
	ev.Project = e.Config.Project.Name
	if e.Emit != nil {
		e.Emit(ev)
	}
}

// ExecuteTask runs a single open task through the full serial pipeline.
func (e *Engine) ExecuteTask(ctx context.Context, task *store.Task) error {
	if err := e.Store.ClaimTask(task.ID); err != nil {
		return err
	}

	e.emit(Event{
		Kind:    EventTaskStarted,
		TaskID:  task.ID,
		Stage:   "init",
		Message: fmt.Sprintf("Claimed %s: %s", task.ID, task.Title),
	})

	runDir := filepath.Join(config.RunsDir(e.RepoPath), task.ID)
	_ = os.MkdirAll(runDir, 0o755)

	workDir := e.RepoPath
	origBranch := ""
	taskBranch := ""
	useWorktree := false
	useGit := gitops.IsGitRepo(ctx, e.RepoPath)
	if useGit {
		origBranch, _ = gitops.CurrentBranch(ctx, e.RepoPath)
		if e.Config.Git.UseWorktree {
			wtPath := filepath.Join(config.RepoDir(e.RepoPath), "worktrees", task.ID)
			branch, err := gitops.EnsureWorktree(ctx, e.RepoPath, wtPath, task.ID, e.Config.Git.BaseBranch)
			if err != nil {
				return e.block(task.ID, "", origBranch, fmt.Sprintf("prepare worktree: %v", err))
			}
			workDir = wtPath
			taskBranch = branch
			useWorktree = true
			_ = e.Store.UpdateStage(task.ID, "init", branch, "")
		} else if e.Config.Git.IsolatedBranch {
			branch, err := gitops.EnsureTaskBranch(ctx, e.RepoPath, task.ID, e.Config.Git.BaseBranch)
			if err != nil {
				return e.block(task.ID, "", origBranch, fmt.Sprintf("prepare branch: %v", err))
			}
			taskBranch = branch
			_ = e.Store.UpdateStage(task.ID, "init", branch, "")
		}
	}

	lessons, _ := e.Store.ListLessons(task.Module, 5)

	// Stage 0: Contract Lock
	contractRel := filepath.Join(config.RepoDirName, config.ContractsDirName, task.ID+".md")
	contractAbs := filepath.Join(e.RepoPath, contractRel)
	contractText, err := e.runContractStage(ctx, workDir, task, contractRel, contractAbs, runDir, lessons)
	if err != nil {
		return e.block(task.ID, workDirIfWT(useWorktree, workDir), origBranch, err.Error())
	}
	_ = e.Store.UpdateStage(task.ID, string(store.StageRed), "", contractRel)

	// Stage 1: Red (Failing Tests)
	redErr, err := e.runRedStage(ctx, workDir, task, contractText, runDir, lessons)
	if err != nil {
		return e.block(task.ID, workDirIfWT(useWorktree, workDir), origBranch, err.Error())
	}

	// Stage 2 + 3: Green <-> Audit loop
	auditFeedback := redErr
	maxAudit := e.Config.Stages.Audit.MaxRetries
	if maxAudit <= 0 {
		maxAudit = 2
	}
	var lastGateOut string
	approved := false

	for auditRound := 1; auditRound <= maxAudit; auditRound++ {
		gateOut, err := e.runGreenStage(ctx, workDir, task, contractText, auditFeedback, runDir, lessons)
		if err != nil {
			return e.block(task.ID, workDirIfWT(useWorktree, workDir), origBranch, err.Error())
		}
		lastGateOut = gateOut

		ok, violations, err := e.runAuditStage(ctx, workDir, task, contractText, lastGateOut, runDir)
		if err != nil {
			return e.block(task.ID, workDirIfWT(useWorktree, workDir), origBranch, err.Error())
		}
		if ok {
			approved = true
			break
		}
		auditFeedback = "Audit rejected implementation:\n- " + strings.Join(violations, "\n- ")
	}

	if !approved {
		return e.block(task.ID, workDirIfWT(useWorktree, workDir), origBranch, "audit rejected after max review cycles: "+auditFeedback)
	}

	// Stage 4: Commit
	sha, err := e.runCommitStage(ctx, workDir, task, useGit, runDir)
	if err != nil {
		return e.block(task.ID, workDirIfWT(useWorktree, workDir), origBranch, err.Error())
	}

	if useWorktree {
		_ = gitops.RemoveWorktree(ctx, e.RepoPath, workDir)
	}
	if useGit && e.Config.Git.AutoMerge && taskBranch != "" {
		_ = gitops.MergeFastForwardOrMerge(ctx, e.RepoPath, taskBranch, e.Config.Git.BaseBranch)
	}

	if err := e.Store.CompleteTask(task.ID, sha); err != nil {
		return err
	}
	e.emit(Event{
		Kind:    EventTaskDone,
		TaskID:  task.ID,
		Stage:   string(store.StageCommit),
		Outcome: "done",
		Message: fmt.Sprintf("Completed %s (commit %s)", task.ID, sha),
	})
	return nil
}

func workDirIfWT(useWT bool, wt string) string {
	if useWT {
		return wt
	}
	return ""
}

func (e *Engine) block(taskID, wtPath, origBranch, reason string) error {
	_ = e.Store.BlockTask(taskID, reason)
	if wtPath != "" {
		_ = gitops.RemoveWorktree(context.Background(), e.RepoPath, wtPath)
	} else if origBranch != "" && e.Config.Git.IsolatedBranch {
		_ = gitops.SwitchBranch(context.Background(), e.RepoPath, origBranch)
	}
	e.emit(Event{
		Kind:    EventTaskBlocked,
		TaskID:  taskID,
		Stage:   "blocked",
		Outcome: "blocked",
		Message: reason,
	})
	return fmt.Errorf("task %s blocked: %s", taskID, reason)
}

func (e *Engine) runContractStage(ctx context.Context, workDir string, task *store.Task, contractRel, contractAbs, runDir string, lessons []store.Lesson) (string, error) {
	if existing, err := os.ReadFile(contractAbs); err == nil && strings.TrimSpace(string(existing)) != "" {
		_ = e.Store.UpdateStage(task.ID, string(store.StageContract), "", contractRel)
		e.emit(Event{
			Kind:    EventStageFinished,
			TaskID:  task.ID,
			Stage:   string(store.StageContract),
			Outcome: "passed",
			Message: "Using existing locked contract " + contractRel,
		})
		return string(existing), nil
	}

	stageCfg := e.stageForTask(task, e.Config.Stages.Contract)
	_ = e.Store.UpdateStage(task.ID, string(store.StageContract), "", contractRel)
	sys, prompt := BuildContractPrompt(workDir, e.Config, task, contractRel, lessons)

	res, err := e.invokeStageAgent(ctx, workDir, task.ID, string(store.StageContract), stageCfg, sys, prompt, true)
	if err != nil {
		return "", fmt.Errorf("contract stage failed: %w", err)
	}
	writeRunArtifact(runDir, "00-contract.log", res.Output)

	// If agent didn't write the contract file directly (read-only), persist its output as the contract.
	if data, err := os.ReadFile(contractAbs); err != nil || strings.TrimSpace(string(data)) == "" {
		_ = os.MkdirAll(filepath.Dir(contractAbs), 0o755)
		if err := os.WriteFile(contractAbs, []byte(res.Output+"\n"), 0o644); err != nil {
			return "", fmt.Errorf("write contract %s: %w", contractRel, err)
		}
	}
	finalContract, _ := os.ReadFile(contractAbs)
	return string(finalContract), nil
}

func (e *Engine) runRedStage(ctx context.Context, workDir string, task *store.Task, contract, runDir string, lessons []store.Lesson) (string, error) {
	stageCfg := e.stageForTask(task, e.Config.Stages.Red)
	_ = e.Store.UpdateStage(task.ID, string(store.StageRed), "", "")

	maxRetries := stageCfg.MaxRetries
	if maxRetries <= 0 {
		maxRetries = 2
	}
	prevFeedback := ""
	for attempt := 1; attempt <= maxRetries; attempt++ {
		sys, prompt := BuildRedPrompt(workDir, e.Config, task, contract, prevFeedback, lessons)
		res, err := e.invokeStageAgent(ctx, workDir, task.ID, string(store.StageRed), stageCfg, sys, prompt, false)
		writeRunArtifact(runDir, fmt.Sprintf("01-red-attempt-%d.log", attempt), res.Output)
		if err != nil {
			prevFeedback = err.Error()
			continue
		}

		// Deterministic Red Gate: TestCmd MUST fail (exit != 0).
		if strings.TrimSpace(e.Config.Gates.TestCmd) == "" {
			return "", fmt.Errorf("gates.test_cmd is empty")
		}
		out, code, gateErr := e.RunGate(ctx, workDir, e.Config.Gates.TestCmd)
		writeRunArtifact(runDir, fmt.Sprintf("01-red-gate-%d.log", attempt), out)
		if code != 0 || gateErr != nil {
			compressed, saved := e.compressForStage(out)
			msg := fmt.Sprintf("Red gate verified failing tests (exit %d)", code)
			if saved > 0 {
				msg += fmt.Sprintf(" [compressed -%d tok]", saved)
			}
			e.emit(Event{
				Kind:    EventGateResult,
				TaskID:  task.ID,
				Stage:   string(store.StageRed),
				Outcome: "passed",
				Message: msg,
			})
			return compressed, nil
		}
		prevFeedback = "Tests passed immediately (exit 0) instead of failing. Write assertions for unimplemented behavior."
		e.emit(Event{
			Kind:    EventGateResult,
			TaskID:  task.ID,
			Stage:   string(store.StageRed),
			Outcome: "failed",
			Message: fmt.Sprintf("Red attempt %d exited 0 (vacuous pass); retrying", attempt),
		})
	}
	return "", fmt.Errorf("red stage failed to produce a failing test after %d attempts", maxRetries)
}

func (e *Engine) runGreenStage(ctx context.Context, workDir string, task *store.Task, contract, feedback, runDir string, lessons []store.Lesson) (string, error) {
	stageCfg := e.stageForTask(task, e.Config.Stages.Green)
	_ = e.Store.UpdateStage(task.ID, string(store.StageGreen), "", "")

	maxRetries := stageCfg.MaxRetries
	if maxRetries <= 0 {
		maxRetries = 3
	}
	curFeedback := feedback
	for attempt := 1; attempt <= maxRetries; attempt++ {
		sys, prompt := BuildGreenPrompt(workDir, e.Config, task, contract, curFeedback, lessons)
		res, err := e.invokeStageAgent(ctx, workDir, task.ID, string(store.StageGreen), stageCfg, sys, prompt, false)
		writeRunArtifact(runDir, fmt.Sprintf("02-green-attempt-%d.log", attempt), res.Output)
		if err != nil {
			curFeedback = err.Error()
			continue
		}

		allPassed, combinedOut := e.runAllGreenGates(ctx, workDir)
		writeRunArtifact(runDir, fmt.Sprintf("02-green-gate-%d.log", attempt), combinedOut)
		if allPassed {
			e.emit(Event{
				Kind:    EventGateResult,
				TaskID:  task.ID,
				Stage:   string(store.StageGreen),
				Outcome: "passed",
				Message: fmt.Sprintf("Green gates passed on attempt %d", attempt),
			})
			return combinedOut, nil
		}
		compressed, saved := e.compressForStage(combinedOut)
		curFeedback = compressed
		msg := fmt.Sprintf("Green gate failed on attempt %d; retrying", attempt)
		if saved > 0 {
			msg += fmt.Sprintf(" [compressed -%d tok]", saved)
		}
		e.emit(Event{
			Kind:    EventGateResult,
			TaskID:  task.ID,
			Stage:   string(store.StageGreen),
			Outcome: "failed",
			Message: msg,
		})
	}
	return "", fmt.Errorf("green stage failed deterministic gates after %d attempts:\n%s", maxRetries, truncate(curFeedback, 1200))
}

func (e *Engine) runAllGreenGates(ctx context.Context, workDir string) (bool, string) {
	gates := []struct {
		name string
		cmd  string
	}{
		{"typecheck", e.Config.Gates.TypecheckCmd},
		{"test", e.Config.Gates.TestCmd},
		{"check", e.Config.Gates.CheckCmd},
		{"build", e.Config.Gates.BuildCmd},
	}

	var b strings.Builder
	for _, g := range gates {
		if strings.TrimSpace(g.cmd) == "" {
			continue
		}
		out, code, err := e.RunGate(ctx, workDir, g.cmd)
		fmt.Fprintf(&b, "$ %s (exit %d)\n%s\n\n", g.cmd, code, out)
		if code != 0 || err != nil {
			return false, b.String()
		}
	}
	return true, b.String()
}

func (e *Engine) runAuditStage(ctx context.Context, workDir string, task *store.Task, contract, gateOut, runDir string) (bool, []string, error) {
	stageCfg := e.stageForTask(task, e.Config.Stages.Audit)
	_ = e.Store.UpdateStage(task.ID, string(store.StageAudit), "", "")

	diff := "(no git diff)"
	if gitops.IsGitRepo(ctx, workDir) {
		if d, err := gitops.Diff(ctx, workDir); err == nil && strings.TrimSpace(d) != "" {
			diff = d
		}
	}
	writeRunArtifact(runDir, "03-diff.patch", diff)

	sys, prompt := BuildAuditPrompt(workDir, e.Config, task, contract, diff, gateOut)
	res, err := e.invokeStageAgent(ctx, workDir, task.ID, string(store.StageAudit), stageCfg, sys, prompt, true)
	writeRunArtifact(runDir, "03-audit.log", res.Output)
	if err != nil {
		return false, nil, fmt.Errorf("audit stage failed: %w", err)
	}

	verdict, parseErr := parseAuditVerdict(res.Output)
	if parseErr != nil {
		return false, []string{"Auditor returned invalid JSON: " + truncate(res.Output, 300)}, nil
	}
	if verdict.Approved {
		e.emit(Event{
			Kind:    EventStageFinished,
			TaskID:  task.ID,
			Stage:   string(store.StageAudit),
			Outcome: "passed",
			Message: "Audit approved changes",
		})
		return true, nil, nil
	}
	e.emit(Event{
		Kind:    EventStageFinished,
		TaskID:  task.ID,
		Stage:   string(store.StageAudit),
		Outcome: "failed",
		Message: fmt.Sprintf("Audit found %d violation(s)", len(verdict.Violations)),
	})
	return false, verdict.Violations, nil
}

func (e *Engine) runCommitStage(ctx context.Context, workDir string, task *store.Task, useGit bool, runDir string) (string, error) {
	_ = e.Store.UpdateStage(task.ID, string(store.StageCommit), "", "")
	if !useGit {
		return "no-git", nil
	}
	dirty, err := gitops.IsDirty(ctx, workDir)
	if err != nil || !dirty {
		return "no-changes", nil
	}

	prefix := e.Config.Git.CommitPrefix
	if prefix == "" {
		prefix = "feat"
	}
	scope := task.Module
	if scope == "" {
		scope = strings.ToLower(task.ID)
	}
	msg := fmt.Sprintf("%s(%s): %s", prefix, scope, task.Title)

	stageCfg := e.stageForTask(task, e.Config.Stages.Commit)
	if stageCfg.Driver != "" {
		diff, _ := gitops.Diff(ctx, workDir)
		sys, prompt := BuildCommitPrompt(task, diff)
		if res, err := e.invokeStageAgent(ctx, workDir, task.ID, string(store.StageCommit), stageCfg, sys, prompt, true); err == nil {
			line := strings.TrimSpace(strings.Split(res.Output, "\n")[0])
			line = strings.Trim(line, "`\"'")
			if line != "" && len(line) <= 90 {
				msg = line
			}
		}
	}

	sha, err := gitops.CommitAll(ctx, workDir, msg)
	if err != nil {
		return "", fmt.Errorf("commit stage: %w", err)
	}
	writeRunArtifact(runDir, "04-commit.txt", fmt.Sprintf("%s %s\n", sha, msg))
	return sha, nil
}

func (e *Engine) invokeStageAgent(ctx context.Context, workDir, taskID, stage string, cfg config.StageConfig, sysPrompt, prompt string, readOnly bool) (driver.Result, error) {
	drv, err := e.ResolveDriver(cfg.Driver)
	if err != nil {
		return driver.Result{}, err
	}

	e.emit(Event{
		Kind:    EventStageStarted,
		TaskID:  taskID,
		Stage:   stage,
		Driver:  drv.Name(),
		Model:   cfg.Model,
		Message: fmt.Sprintf("Running %s via %s (%s)", stage, drv.Name(), cfg.Model),
	})

	var fl *lock.FileLock
	if drv.UsesLocalOllamaFor(cfg.Model) && e.Config.Hardware.LockOllama && e.LockPath != "" {
		fl = lock.New(e.LockPath)
		if err := fl.Acquire(ctx, lock.Holder{
			Project: e.Config.Project.Name,
			TaskID:  taskID,
			Stage:   stage,
			Model:   cfg.Model,
		}); err != nil {
			return driver.Result{}, fmt.Errorf("acquire ollama lock: %w", err)
		}
		defer func() { _ = fl.Release() }()
	}

	start := time.Now()
	res, err := drv.Run(ctx, driver.Request{
		WorkDir:      workDir,
		Model:        cfg.Model,
		SystemPrompt: sysPrompt,
		Prompt:       prompt,
		Tools:        cfg.Tools,
		NumCtx:       cfg.NumCtx,
		ReadOnly:     readOnly,
		Timeout:      time.Duration(cfg.TimeoutSec) * time.Second,
		OnOutput: func(line string) {
			e.emit(Event{
				Kind:    EventStageOutput,
				TaskID:  taskID,
				Stage:   stage,
				Driver:  drv.Name(),
				Model:   cfg.Model,
				Message: line,
			})
		},
	})
	duration := time.Since(start)
	outcome := "passed"
	if err != nil {
		outcome = "error"
	}
	_ = e.Store.AddRun(store.RunRecord{
		TaskID:     taskID,
		Stage:      stage,
		Driver:     drv.Name(),
		Model:      cfg.Model,
		Outcome:    outcome,
		Summary:    truncate(res.Output, 400),
		DurationMs: duration.Milliseconds(),
	})
	return res, err
}

func (e *Engine) compressForStage(raw string) (string, int) {
	if !e.Config.Hardware.CompressOutput {
		return raw, 0
	}
	return ctxbudget.CompressOutput(raw, e.Config.Hardware.MaxOutputTokens)
}

func (e *Engine) stageForTask(task *store.Task, base config.StageConfig) config.StageConfig {
	if task.Driver != "" {
		base.Driver = task.Driver
	}
	return base
}

type auditVerdict struct {
	Approved   bool     `json:"approved"`
	Violations []string `json:"violations"`
}

func parseAuditVerdict(raw string) (auditVerdict, error) {
	cleaned := strings.TrimSpace(raw)
	if start := strings.Index(cleaned, "{"); start >= 0 {
		if end := strings.LastIndex(cleaned, "}"); end > start {
			cleaned = cleaned[start : end+1]
		}
	}
	var v auditVerdict
	if err := json.Unmarshal([]byte(cleaned), &v); err != nil {
		return v, err
	}
	if !v.Approved && len(v.Violations) == 0 {
		v.Violations = []string{"unspecified audit failure"}
	}
	return v, nil
}

func defaultGateRunner(ctx context.Context, repoPath, cmdLine string) (string, int, error) {
	cmd := exec.CommandContext(ctx, "sh", "-c", cmdLine)
	cmd.Dir = repoPath
	cmd.Env = driver.BuildChildEnv(map[string]string{"CI": "true"})
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	code := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			code = ee.ExitCode()
		} else {
			code = -1
		}
	}
	return strings.TrimSpace(buf.String()), code, err
}

func writeRunArtifact(runDir, name, content string) {
	_ = os.WriteFile(filepath.Join(runDir, name), []byte(content), 0o644)
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}
