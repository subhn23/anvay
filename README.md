# anvay (अन्वय)

**`anvay`** is a multi-harness, role-isolated TDD orchestrator with a detachable/re-attachable terminal UI and a 24×7 background daemon.

It is designed for constrained local hardware (such as a 24 GB Apple Silicon Mac running Ollama) **and** mixed cloud/local harnesses—supporting **`pi`**, **`omp`**, **`opencode`**, **`claude`**, and **`agy`** behind one standard, repo-local workflow.

## Screenshots

Rendered from the TUI with made-up projects and tasks.

**Terminal UI during the Green stage**

<img src="docs/screenshots/tui.png" width="800" alt="Terminal UI during the Green stage">

## Why `anvay`

Instead of compressing long conversations inside a single session where assumptions bleed across roles, `anvay` runs every task through **5 air-gapped, serial stages** with deterministic shell gates:

1. **Stage 0 — Contract (`contract`)**: Locks types, interfaces, file scope, and acceptance criteria in `.anvay/contracts/<task>.md`.
2. **Stage 1 — Red (`red`)**: Spawns a fresh test-only agent. Verifies `test_cmd` **fails** (`exit != 0`) before any implementation exists.
3. **Stage 2 — Green (`green`)**: Spawns a fresh developer agent seeing only the failing test + error output + contract + project `AGENTS.md`. Verifies `typecheck`, `test`, `check`, and `build` gates **pass**.
4. **Stage 3 — Audit (`audit`)**: Spawns a fresh read-only auditor checking `git diff` against the contract and project guidelines. Rejections feed only the violation list back to Stage 2.
5. **Stage 4 — Commit (`commit`)**: Commits cleanly on an isolated `anvay/<task>` branch, records the commit SHA in `.anvay/tasks.db`, and moves to the next unblocked task.

## Key Features

- **Detachable / Re-attachable Bubble Tea TUI**: Press `D` (or `q` → `[d]`) to detach the UI while the background daemon continues running 24×7. Run `anvay` again anytime to reattach to the live serial pipeline, logs, contracts, and diffs. Or choose `[s] Stop entire process` (or `anvay stop`) to shut down the daemon cleanly.
- **Multi-Project 24×7 Scheduler**: Register all your repos (`anvay init`) in `~/.config/anvay/projects.json`.
- **Global Ollama Hardware Lock**: Local Ollama turns (`pi`, `omp`) acquire `~/.local/state/anvay/ollama.lock` so `OLLAMA_MAX_LOADED_MODELS=1` never thrashes unified memory across projects.
- **Pluggable Harnesses**: Route each stage independently to `pi`, `omp`, `opencode`, `claude`, or `agy` in `.anvay/config.yaml` (or override per task).
- **Deterministic Context Compression (`ctxbudget`)**: Strips ANSI noise, deduplicates repeated lines, and preserves error diagnostics + head/tail within strict token budgets with zero LLM calls.
- **Git Worktree Isolation & Module Lessons**: Optional per-task worktrees (`.anvay/worktrees/<task>`) and module lesson capture (`anvay lesson add`).
- **Stdio MCP Server + Auto-Scaffolding**: `anvay mcp` and `anvay scaffold` wire `.mcp.json`, `opencode.json`, and `.anvay/AGENT_FLOW.md` so any agent (`pi`, `omp`, `opencode`, `claude`, `agy`) shares the exact same SQLite queue, contracts, and lessons.

## Quick Start

```bash
go build -o ~/.local/bin/anvay ./cmd/anvay

cd /path/to/your/project
anvay init
anvay task add --module core --priority 1 --desc "Spec here" "Implement feature X"
anvay            # opens TUI (detach anytime with D, stop daemon with q -> s or anvay stop)
```
