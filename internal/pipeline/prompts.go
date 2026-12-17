package pipeline

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/subhn23/anvay/internal/config"
	"github.com/subhn23/anvay/internal/ctxbudget"
	"github.com/subhn23/anvay/internal/store"
)

const maxAnchorBytes = 8000

func loadAnchors(repoPath string, anchors []string) string {
	var b strings.Builder
	for _, rel := range anchors {
		p := filepath.Join(repoPath, rel)
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		text := strings.TrimSpace(string(data))
		if len(text) > maxAnchorBytes {
			text = text[:maxAnchorBytes] + "\n... [truncated]"
		}
		fmt.Fprintf(&b, "### Anchor: %s\n%s\n\n", rel, text)
	}
	return strings.TrimSpace(b.String())
}

func formatLessons(lessons []store.Lesson) string {
	if len(lessons) == 0 {
		return ""
	}
	var b strings.Builder
	for _, l := range lessons {
		fmt.Fprintf(&b, "- [%s] %s\n", emptyIf(l.Module, "global"), l.Content)
	}
	return strings.TrimSpace(b.String())
}

func budgetText(cfg *config.RepoConfig, raw string, defaultTokens int) string {
	if raw == "" {
		return ""
	}
	maxTok := defaultTokens
	if cfg != nil && cfg.Hardware.MaxOutputTokens > 0 {
		maxTok = cfg.Hardware.MaxOutputTokens
	}
	if cfg != nil && !cfg.Hardware.CompressOutput {
		if ctxbudget.EstimateTokens(raw) > maxTok && maxTok*4 < len(raw) {
			return raw[:maxTok*4] + "\n... [truncated]"
		}
		return raw
	}
	out, _ := ctxbudget.CompressOutput(raw, maxTok)
	return out
}

func BuildContractPrompt(repoPath string, cfg *config.RepoConfig, task *store.Task, contractPath string, lessons []store.Lesson) (string, string) {
	sys := "You are a strict software architect. Define an unambiguous, minimal module contract without writing implementation code."
	anchors := loadAnchors(repoPath, cfg.Anchors)

	var p strings.Builder
	fmt.Fprintf(&p, "Create or refine the locked contract file at `%s` for task %s.\n\n", contractPath, task.ID)
	fmt.Fprintf(&p, "## Task\n- Title: %s\n- Module: %s\n- Description:\n%s\n", task.Title, task.Module, task.Description)
	if len(task.TargetFiles) > 0 {
		fmt.Fprintf(&p, "- Target Files: %s\n", strings.Join(task.TargetFiles, ", "))
	}
	if len(task.TestFiles) > 0 {
		fmt.Fprintf(&p, "- Test Files: %s\n", strings.Join(task.TestFiles, ", "))
	}
	if ls := formatLessons(lessons); ls != "" {
		fmt.Fprintf(&p, "\n## Captured Module Lessons\n%s\n", ls)
	}
	if anchors != "" {
		fmt.Fprintf(&p, "\n## Project Guidelines\n%s\n", anchors)
	}
	p.WriteString("\n## Required Output\nWrite ONLY the contract markdown (either directly to the contract file or as your response) containing:\n1. Exact file paths to create/modify\n2. Exact exported types, function signatures, or CLI/UI behaviors\n3. Edge cases & acceptance criteria\n4. Explicit non-goals (what NOT to touch)\n")
	return sys, p.String()
}

func BuildRedPrompt(repoPath string, cfg *config.RepoConfig, task *store.Task, contract, prevErr string, lessons []store.Lesson) (string, string) {
	sys := "You are the Test Agent (TDD Red Phase). Write failing tests ONLY. Do NOT implement production code. Do NOT modify non-test source files."
	anchors := loadAnchors(repoPath, cfg.Anchors)

	var p strings.Builder
	fmt.Fprintf(&p, "Write failing tests for task %s: %s\n\n", task.ID, task.Title)
	if task.Description != "" {
		fmt.Fprintf(&p, "## Task Spec\n%s\n\n", task.Description)
	}
	if len(task.TestFiles) > 0 {
		fmt.Fprintf(&p, "## Allowed Test Files\n%s\n\n", strings.Join(task.TestFiles, ", "))
	}
	if len(task.TargetFiles) > 0 {
		fmt.Fprintf(&p, "## Target Implementation Files (DO NOT EDIT THESE IN RED PHASE)\n%s\n\n", strings.Join(task.TargetFiles, ", "))
	}
	if contract != "" {
		fmt.Fprintf(&p, "## Locked Contract\n%s\n\n", contract)
	}
	if ls := formatLessons(lessons); ls != "" {
		fmt.Fprintf(&p, "## Captured Module Lessons\n%s\n\n", ls)
	}
	if anchors != "" {
		fmt.Fprintf(&p, "## Project Guidelines\n%s\n\n", anchors)
	}
	if prevErr != "" {
		fmt.Fprintf(&p, "## Previous Red Gate Feedback\nYour previous tests did not fail as expected:\n```\n%s\n```\nFix the tests so they genuinely assert the missing behavior and fail before implementation.\n", budgetText(cfg, prevErr, 2000))
	}
	return sys, p.String()
}

func BuildGreenPrompt(repoPath string, cfg *config.RepoConfig, task *store.Task, contract, failureOrAudit string, lessons []store.Lesson) (string, string) {
	sys := "You are the Developer Agent (TDD Green Phase). Implement the minimal, clean production code needed to satisfy the failing tests and project guidelines. Do NOT weaken or delete assertions in existing tests."
	anchors := loadAnchors(repoPath, cfg.Anchors)

	var p strings.Builder
	fmt.Fprintf(&p, "Implement task %s: %s\n\n", task.ID, task.Title)
	if len(task.TargetFiles) > 0 {
		fmt.Fprintf(&p, "## Target Implementation Files\n%s\n\n", strings.Join(task.TargetFiles, ", "))
	}
	if len(task.TestFiles) > 0 {
		fmt.Fprintf(&p, "## Test Files\n%s\n\n", strings.Join(task.TestFiles, ", "))
	}
	if contract != "" {
		fmt.Fprintf(&p, "## Locked Contract\n%s\n\n", contract)
	}
	if ls := formatLessons(lessons); ls != "" {
		fmt.Fprintf(&p, "## Captured Module Lessons\n%s\n\n", ls)
	}
	if anchors != "" {
		fmt.Fprintf(&p, "## Project Guidelines\n%s\n\n", anchors)
	}
	if failureOrAudit != "" {
		fmt.Fprintf(&p, "## Current Failure / Review Violations to Fix\n```\n%s\n```\n", budgetText(cfg, failureOrAudit, 2500))
	}
	return sys, p.String()
}

func BuildAuditPrompt(repoPath string, cfg *config.RepoConfig, task *store.Task, contract, diff, gateOut string) (string, string) {
	sys := "You are the Verifier & Security Auditor (Read-Only). Check the git diff strictly against the contract and project guidelines. Never edit files. Respond ONLY with JSON: {\"approved\": true|false, \"violations\": [\"...\"]}."
	anchors := loadAnchors(repoPath, cfg.Anchors)

	diff = budgetText(cfg, diff, 4000)
	gateOut = budgetText(cfg, gateOut, 1500)

	var p strings.Builder
	fmt.Fprintf(&p, "Audit task %s: %s\n\n", task.ID, task.Title)
	if contract != "" {
		fmt.Fprintf(&p, "## Locked Contract\n%s\n\n", contract)
	}
	if anchors != "" {
		fmt.Fprintf(&p, "## Project Guidelines\n%s\n\n", anchors)
	}
	fmt.Fprintf(&p, "## Git Diff\n```diff\n%s\n```\n\n", diff)
	fmt.Fprintf(&p, "## Deterministic Gate Output\n```\n%s\n```\n\n", gateOut)
	p.WriteString("Check for:\n1. Any violation of project guidelines\n2. Hardcoded stubs/TODOs/placeholders or weakened test assertions\n3. Missing edge cases from the contract\n\nRespond ONLY with JSON: {\"approved\": true|false, \"violations\": [\"...\"]}\n")
	return sys, p.String()
}

func BuildCommitPrompt(task *store.Task, diff string) (string, string) {
	sys := "Generate a single-line conventional commit message (max 72 chars). Output ONLY the commit message line."
	compressed, _ := ctxbudget.CompressOutput(diff, 1000)
	p := fmt.Sprintf("Task %s (%s): %s\nDiff summary:\n%s", task.ID, task.Module, task.Title, compressed)
	return sys, p
}

func emptyIf(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return s
}
