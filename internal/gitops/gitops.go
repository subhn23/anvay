package gitops

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
)

func runGit(ctx context.Context, repoPath string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = repoPath
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		return strings.TrimSpace(stdout.String()), fmt.Errorf("git %s: %w (%s)", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(stdout.String()), nil
}

func IsGitRepo(ctx context.Context, repoPath string) bool {
	_, err := runGit(ctx, repoPath, "rev-parse", "--is-inside-work-tree")
	return err == nil
}

func CurrentBranch(ctx context.Context, repoPath string) (string, error) {
	return runGit(ctx, repoPath, "rev-parse", "--abbrev-ref", "HEAD")
}

func IsDirty(ctx context.Context, repoPath string) (bool, error) {
	out, err := runGit(ctx, repoPath, "status", "--porcelain")
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(out) != "", nil
}

// EnsureTaskBranch creates or switches to a task branch (`anvay/<taskID>`).
func EnsureTaskBranch(ctx context.Context, repoPath, taskID, baseBranch string) (string, error) {
	branch := "anvay/" + strings.ToLower(strings.ReplaceAll(taskID, " ", "-"))
	cur, err := CurrentBranch(ctx, repoPath)
	if err == nil && cur == branch {
		return branch, nil
	}
	if _, err := runGit(ctx, repoPath, "rev-parse", "--verify", branch); err == nil {
		_, err = runGit(ctx, repoPath, "checkout", branch)
		return branch, err
	}
	if baseBranch != "" {
		if _, err := runGit(ctx, repoPath, "rev-parse", "--verify", baseBranch); err == nil {
			_, err = runGit(ctx, repoPath, "checkout", "-b", branch, baseBranch)
			return branch, err
		}
	}
	_, err = runGit(ctx, repoPath, "checkout", "-b", branch)
	return branch, err
}

// Diff returns the working tree diff (staged + unstaged + untracked summary).
func Diff(ctx context.Context, repoPath string) (string, error) {
	tracked, err := runGit(ctx, repoPath, "diff", "HEAD")
	if err != nil {
		// Fallback for repos with no commits yet or single diff.
		tracked, _ = runGit(ctx, repoPath, "diff")
	}
	untracked, _ := runGit(ctx, repoPath, "ls-files", "--others", "--exclude-standard")
	var b strings.Builder
	if tracked != "" {
		b.WriteString(tracked)
	}
	if untracked != "" {
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString("Untracked files:\n")
		for _, line := range strings.Split(untracked, "\n") {
			if strings.TrimSpace(line) != "" && !strings.HasPrefix(line, ".anvay/") {
				b.WriteString("+ " + line + "\n")
			}
		}
	}
	return b.String(), nil
}

// CommitAll stages project changes (excluding .anvay/runs logs) and commits.
func CommitAll(ctx context.Context, repoPath, message string) (string, error) {
	if _, err := runGit(ctx, repoPath, "add", "-A"); err != nil {
		return "", err
	}
	// Never commit ephemeral run logs inside .anvay/runs.
	_, _ = runGit(ctx, repoPath, "reset", "HEAD", "--", ".anvay/runs", ".anvay/tasks.db", ".anvay/tasks.db-wal", ".anvay/tasks.db-shm")
	if _, err := runGit(ctx, repoPath, "commit", "-m", message); err != nil {
		return "", err
	}
	return runGit(ctx, repoPath, "rev-parse", "--short", "HEAD")
}

// QuarantineBranch resets dirty changes or leaves them safely on the task branch and returns to baseBranch.
func SwitchBranch(ctx context.Context, repoPath, branch string) error {
	if branch == "" {
		return nil
	}
	_, err := runGit(ctx, repoPath, "checkout", branch)
	return err
}

// EnsureWorktree creates an isolated git worktree at worktreePath for branch `anvay/<taskID>`.
func EnsureWorktree(ctx context.Context, repoPath, worktreePath, taskID, baseBranch string) (string, error) {
	branch := "anvay/" + strings.ToLower(strings.ReplaceAll(taskID, " ", "-"))
	if _, err := runGit(ctx, worktreePath, "rev-parse", "--is-inside-work-tree"); err == nil {
		return branch, nil
	}
	if _, err := runGit(ctx, repoPath, "rev-parse", "--verify", branch); err == nil {
		_, err = runGit(ctx, repoPath, "worktree", "add", worktreePath, branch)
		return branch, err
	}
	if baseBranch != "" {
		if _, err := runGit(ctx, repoPath, "rev-parse", "--verify", baseBranch); err == nil {
			_, err = runGit(ctx, repoPath, "worktree", "add", "-b", branch, worktreePath, baseBranch)
			return branch, err
		}
	}
	_, err := runGit(ctx, repoPath, "worktree", "add", "-b", branch, worktreePath)
	return branch, err
}

func RemoveWorktree(ctx context.Context, repoPath, worktreePath string) error {
	_, err := runGit(ctx, repoPath, "worktree", "remove", "--force", worktreePath)
	return err
}

func MergeFastForwardOrMerge(ctx context.Context, repoPath, branch, baseBranch string) error {
	if baseBranch != "" {
		if _, err := runGit(ctx, repoPath, "checkout", baseBranch); err != nil {
			return err
		}
	}
	_, err := runGit(ctx, repoPath, "merge", "--no-ff", branch, "-m", "merge: "+branch)
	return err
}
