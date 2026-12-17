package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/subhn23/anvay/internal/config"
	"github.com/subhn23/anvay/internal/daemon"
	"github.com/subhn23/anvay/internal/driver"
	"github.com/subhn23/anvay/internal/lock"
	"github.com/subhn23/anvay/internal/mcp"
	"github.com/subhn23/anvay/internal/pipeline"
	"github.com/subhn23/anvay/internal/scaffold"
	"github.com/subhn23/anvay/internal/store"
	"github.com/subhn23/anvay/internal/tui"
)

func main() {
	if len(os.Args) < 2 {
		if err := runTUI(false); err != nil {
			fatalf("tui: %v", err)
		}
		return
	}

	sub := os.Args[1]
	args := os.Args[2:]

	var err error
	switch sub {
	case "tui":
		err = runTUI(false)
	case "start":
		err = runStart(args)
	case "stop":
		err = runStop()
	case "pause":
		err = runSimpleAction("pause", "Queue paused.")
	case "resume":
		err = runSimpleAction("resume", "Queue resumed.")
	case "status":
		err = runStatus(args)
	case "daemon":
		err = runDaemon(args)
	case "init":
		err = runInit(args)
	case "scaffold":
		err = runScaffold(args)
	case "mcp":
		err = runMCP(args)
	case "project":
		err = runProject(args)
	case "task":
		err = runTask(args)
	case "lesson":
		err = runLesson(args)
	case "run":
		err = runOnce(args)
	case "doctor":
		runDoctor()
	case "help", "-h", "--help":
		printUsage()
	default:
		printUsage()
		os.Exit(2)
	}

	if err != nil {
		fatalf("%v", err)
	}
}

func runTUI(startRunning bool) error {
	client, err := daemon.NewClient("")
	if err != nil {
		return err
	}
	if _, err := client.EnsureBackground(!startRunning); err != nil {
		return err
	}
	subCh, closeFn, err := client.Subscribe()
	if err != nil {
		return err
	}
	defer closeFn()

	m := tui.NewModel(client, subCh, closeFn)
	prog := tea.NewProgram(m, tea.WithAltScreen())
	finalModel, err := prog.Run()
	if err != nil {
		return err
	}
	if fm, ok := finalModel.(tui.Model); ok {
		switch fm.ExitChoice {
		case tui.ExitDetachOnly:
			fmt.Printf("Detached UI. anvay daemon (PID %d) is running in the background.\nRun 'anvay' anytime to reattach, or 'anvay stop' to stop the daemon.\n", fm.DaemonPID)
		case tui.ExitStopDaemon:
			fmt.Println("Stopped anvay daemon and exited.")
		}
	}
	return nil
}

func runStart(args []string) error {
	fs := flag.NewFlagSet("start", flag.ExitOnError)
	attach := fs.Bool("tui", false, "attach TUI after starting")
	_ = fs.Parse(args)

	client, err := daemon.NewClient("")
	if err != nil {
		return err
	}
	spawned, err := client.EnsureBackground(false)
	if err != nil {
		return err
	}
	if !spawned {
		if _, err := client.Send(daemon.Request{Action: "resume"}); err != nil {
			return err
		}
	}
	fmt.Println("anvay background daemon is running.")
	if *attach {
		return runTUI(true)
	}
	return nil
}

func runStop() error {
	client, err := daemon.NewClient("")
	if err != nil {
		return err
	}
	if !client.IsRunning() {
		fmt.Println("anvay daemon is not running.")
		return nil
	}
	if _, err := client.Send(daemon.Request{Action: "stop"}); err != nil {
		return err
	}
	fmt.Println("Stopped anvay daemon.")
	return nil
}

func runSimpleAction(action, msg string) error {
	client, err := daemon.NewClient("")
	if err != nil {
		return err
	}
	if !client.IsRunning() {
		return fmt.Errorf("anvay daemon is not running (run 'anvay start' or 'anvay')")
	}
	if _, err := client.Send(daemon.Request{Action: action}); err != nil {
		return err
	}
	fmt.Println(msg)
	return nil
}

func runStatus(args []string) error {
	fs := flag.NewFlagSet("status", flag.ExitOnError)
	asJSON := fs.Bool("json", false, "output JSON")
	_ = fs.Parse(args)

	client, err := daemon.NewClient("")
	if err != nil {
		return err
	}
	if !client.IsRunning() {
		if *asJSON {
			fmt.Println(`{"running":false}`)
			return nil
		}
		fmt.Println("Daemon: stopped")
		return nil
	}
	snap, err := client.Status()
	if err != nil {
		return err
	}
	if *asJSON {
		b, _ := json.MarshalIndent(snap, "", "  ")
		fmt.Println(string(b))
		return nil
	}
	fmt.Printf("Daemon : %s (PID %d)\n", snap.State, snap.PID)
	if snap.OllamaLocked {
		fmt.Printf("Ollama : LOCKED (%+v)\n", snap.OllamaHolder)
	} else {
		fmt.Println("Ollama : idle")
	}
	if snap.ActiveTaskID != "" {
		fmt.Printf("Active : %s/%s stage=%s (%s %s)\n", snap.ActiveProject, snap.ActiveTaskID, snap.ActiveStage, snap.ActiveDriver, snap.ActiveModel)
	}
	for _, p := range snap.Projects {
		fmt.Printf("- %-16s [enabled=%v] tasks=%d (%s)\n", p.Entry.Name, p.Entry.Enabled, len(p.Tasks), p.Entry.Path)
	}
	return nil
}

func runDaemon(args []string) error {
	fs := flag.NewFlagSet("daemon", flag.ExitOnError)
	paused := fs.Bool("paused", false, "start paused until resumed")
	noSleep := fs.Bool("no-sleep-prevent", false, "disable caffeinate")
	_ = fs.Parse(args)

	srv, err := daemon.NewServer(daemon.Options{
		StartPaused:  *paused,
		PreventSleep: !*noSleep,
	})
	if err != nil {
		return err
	}

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigCh
		srv.Shutdown()
	}()

	return srv.Run(!*noSleep)
}

func runInit(args []string) error {
	fs := flag.NewFlagSet("init", flag.ExitOnError)
	name := fs.String("name", "", "project name override")
	prio := fs.Int("priority", 10, "queue priority (lower runs first)")
	withAgents := fs.Bool("scaffold", true, "scaffold .mcp.json, opencode.json, and .anvay/AGENT_FLOW.md")
	_ = fs.Parse(args)

	repoPath := "."
	if fs.NArg() > 0 {
		repoPath = fs.Arg(0)
	}
	res, err := scaffold.Apply(scaffold.Options{
		RepoPath:       repoPath,
		WithMCP:        *withAgents,
		WithOpenCode:   *withAgents,
		WithGitIgnore:  true,
		WithAgentGuide: true,
		RegisterGlobal: true,
		Priority:       *prio,
		NameOverride:   *name,
	})
	if err != nil {
		return err
	}
	fmt.Printf("Initialized %q (stack=%s, files=%d)\n", res.Config.Project.Name, res.Config.Project.Stack, len(res.FilesTouched))
	return nil
}

func runScaffold(args []string) error {
	fs := flag.NewFlagSet("scaffold", flag.ExitOnError)
	dir := fs.String("dir", ".", "repo path")
	withMCP := fs.Bool("mcp", true, "create/merge .mcp.json for claude/pi")
	withOC := fs.Bool("opencode", true, "create/merge opencode.json for OpenCode")
	register := fs.Bool("register", true, "register project globally")
	_ = fs.Parse(args)

	res, err := scaffold.Apply(scaffold.Options{
		RepoPath:       *dir,
		WithMCP:        *withMCP,
		WithOpenCode:   *withOC,
		WithGitIgnore:  true,
		WithAgentGuide: true,
		RegisterGlobal: *register,
		Priority:       10,
	})
	if err != nil {
		return err
	}
	fmt.Printf("Scaffolded %q (%s):\n", res.Config.Project.Name, res.Config.Project.Stack)
	for _, f := range res.FilesTouched {
		fmt.Printf("  - %s\n", f)
	}
	return nil
}

func runMCP(args []string) error {
	fs := flag.NewFlagSet("mcp", flag.ExitOnError)
	dir := fs.String("dir", ".", "repo path")
	_ = fs.Parse(args)
	srv := mcp.NewServer(*dir)
	return srv.Serve(os.Stdin, os.Stdout)
}

func runProject(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: anvay project <list|enable|disable> [name]")
	}
	switch args[0] {
	case "list":
		reg, err := config.LoadProjectsRegistry()
		if err != nil {
			return err
		}
		for _, p := range reg.Projects {
			fmt.Printf("%-16s enabled=%-5v prio=%-3d %s\n", p.Name, p.Enabled, p.Priority, p.Path)
		}
		return nil
	case "enable":
		if len(args) < 2 {
			return fmt.Errorf("usage: anvay project enable <name>")
		}
		return config.SetProjectEnabled(args[1], true)
	case "disable":
		if len(args) < 2 {
			return fmt.Errorf("usage: anvay project disable <name>")
		}
		return config.SetProjectEnabled(args[1], false)
	default:
		return fmt.Errorf("unknown project subcommand %q", args[0])
	}
}

func runTask(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: anvay task <add|list|show|next|close|block|unblock>")
	}
	sub := args[0]
	rest := args[1:]

	repoPath := "."
	switch sub {
	case "add":
		fs := flag.NewFlagSet("task add", flag.ExitOnError)
		dir := fs.String("dir", ".", "repo path")
		module := fs.String("module", "", "module name")
		desc := fs.String("desc", "", "task specification")
		prio := fs.Int("priority", 10, "priority")
		targets := fs.String("targets", "", "comma-separated target files")
		tests := fs.String("tests", "", "comma-separated test files")
		deps := fs.String("deps", "", "comma-separated dependency task IDs")
		drv := fs.String("driver", "", "driver override (pi|omp|claude|agy)")
		asJSON := fs.Bool("json", false, "output JSON")
		_ = fs.Parse(rest)
		title := strings.Join(fs.Args(), " ")
		st, err := store.Open(config.RepoDBPath(*dir))
		if err != nil {
			return err
		}
		defer st.Close()
		t, err := st.CreateTask(store.CreateTaskInput{
			Title:       title,
			Description: *desc,
			Module:      *module,
			Priority:    *prio,
			TargetFiles: splitCSV(*targets),
			TestFiles:   splitCSV(*tests),
			DependsOn:   splitCSV(*deps),
			Driver:      *drv,
		})
		if err != nil {
			return err
		}
		if *asJSON {
			b, _ := json.MarshalIndent(t, "", "  ")
			fmt.Println(string(b))
		} else {
			fmt.Printf("Created %s: %s\n", t.ID, t.Title)
		}
		return nil

	case "list":
		fs := flag.NewFlagSet("task list", flag.ExitOnError)
		dir := fs.String("dir", repoPath, "repo path")
		status := fs.String("status", "all", "filter status")
		asJSON := fs.Bool("json", false, "output JSON")
		_ = fs.Parse(rest)
		st, err := store.Open(config.RepoDBPath(*dir))
		if err != nil {
			return err
		}
		defer st.Close()
		tasks, err := st.ListTasks(*status)
		if err != nil {
			return err
		}
		if *asJSON {
			b, _ := json.MarshalIndent(tasks, "", "  ")
			fmt.Println(string(b))
			return nil
		}
		for _, t := range tasks {
			fmt.Printf("%-6s [%-11s] p%-2d %-12s %s\n", t.ID, t.Status, t.Priority, t.Module, t.Title)
		}
		return nil

	case "show":
		fs := flag.NewFlagSet("task show", flag.ExitOnError)
		dir := fs.String("dir", repoPath, "repo path")
		asJSON := fs.Bool("json", false, "output JSON")
		_ = fs.Parse(rest)
		if fs.NArg() < 1 {
			return fmt.Errorf("usage: anvay task show <id>")
		}
		st, err := store.Open(config.RepoDBPath(*dir))
		if err != nil {
			return err
		}
		defer st.Close()
		t, err := st.GetTask(fs.Arg(0))
		if err != nil {
			return err
		}
		b, _ := json.MarshalIndent(t, "", "  ")
		if *asJSON || true {
			fmt.Println(string(b))
		}
		return nil

	case "next":
		fs := flag.NewFlagSet("task next", flag.ExitOnError)
		dir := fs.String("dir", repoPath, "repo path")
		asJSON := fs.Bool("json", false, "output JSON")
		_ = fs.Parse(rest)
		st, err := store.Open(config.RepoDBPath(*dir))
		if err != nil {
			return err
		}
		defer st.Close()
		t, err := st.NextReadyTask()
		if err != nil {
			return err
		}
		if t == nil {
			if *asJSON {
				fmt.Println("null")
			} else {
				fmt.Println("No ready tasks.")
			}
			return nil
		}
		if *asJSON {
			b, _ := json.MarshalIndent(t, "", "  ")
			fmt.Println(string(b))
		} else {
			fmt.Printf("%s: %s\n", t.ID, t.Title)
		}
		return nil

	case "close":
		fs := flag.NewFlagSet("task close", flag.ExitOnError)
		dir := fs.String("dir", repoPath, "repo path")
		sha := fs.String("sha", "manual", "commit SHA")
		_ = fs.Parse(rest)
		if fs.NArg() < 1 {
			return fmt.Errorf("usage: anvay task close <id>")
		}
		st, err := store.Open(config.RepoDBPath(*dir))
		if err != nil {
			return err
		}
		defer st.Close()
		return st.CompleteTask(fs.Arg(0), *sha)

	case "block":
		fs := flag.NewFlagSet("task block", flag.ExitOnError)
		dir := fs.String("dir", repoPath, "repo path")
		reason := fs.String("reason", "blocked manually", "block reason")
		_ = fs.Parse(rest)
		if fs.NArg() < 1 {
			return fmt.Errorf("usage: anvay task block <id>")
		}
		st, err := store.Open(config.RepoDBPath(*dir))
		if err != nil {
			return err
		}
		defer st.Close()
		return st.BlockTask(fs.Arg(0), *reason)

	case "unblock":
		fs := flag.NewFlagSet("task unblock", flag.ExitOnError)
		dir := fs.String("dir", repoPath, "repo path")
		_ = fs.Parse(rest)
		if fs.NArg() < 1 {
			return fmt.Errorf("usage: anvay task unblock <id>")
		}
		st, err := store.Open(config.RepoDBPath(*dir))
		if err != nil {
			return err
		}
		defer st.Close()
		return st.ReopenTask(fs.Arg(0))

	case "note":
		fs := flag.NewFlagSet("task note", flag.ExitOnError)
		dir := fs.String("dir", repoPath, "repo path")
		_ = fs.Parse(rest)
		if fs.NArg() < 2 {
			return fmt.Errorf("usage: anvay task note <id> <text>")
		}
		st, err := store.Open(config.RepoDBPath(*dir))
		if err != nil {
			return err
		}
		defer st.Close()
		return st.AppendTaskNote(fs.Arg(0), strings.Join(fs.Args()[1:], " "))

	default:
		return fmt.Errorf("unknown task subcommand %q", sub)
	}
}

func runLesson(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: anvay lesson <add|list>")
	}
	switch args[0] {
	case "add":
		fs := flag.NewFlagSet("lesson add", flag.ExitOnError)
		dir := fs.String("dir", ".", "repo path")
		module := fs.String("module", "", "module name")
		taskID := fs.String("task", "", "task id")
		_ = fs.Parse(args[1:])
		content := strings.Join(fs.Args(), " ")
		st, err := store.Open(config.RepoDBPath(*dir))
		if err != nil {
			return err
		}
		defer st.Close()
		l, err := st.AddLesson(*module, *taskID, content)
		if err != nil {
			return err
		}
		fmt.Printf("Recorded lesson #%d [%s]\n", l.ID, l.Module)
		return nil
	case "list":
		fs := flag.NewFlagSet("lesson list", flag.ExitOnError)
		dir := fs.String("dir", ".", "repo path")
		module := fs.String("module", "", "module filter")
		asJSON := fs.Bool("json", false, "output JSON")
		_ = fs.Parse(args[1:])
		st, err := store.Open(config.RepoDBPath(*dir))
		if err != nil {
			return err
		}
		defer st.Close()
		lessons, err := st.ListLessons(*module, 30)
		if err != nil {
			return err
		}
		if *asJSON {
			b, _ := json.MarshalIndent(lessons, "", "  ")
			fmt.Println(string(b))
			return nil
		}
		for _, l := range lessons {
			fmt.Printf("#%-3d [%-10s] %s\n", l.ID, l.Module, l.Content)
		}
		return nil
	default:
		return fmt.Errorf("unknown lesson subcommand %q", args[0])
	}
}

func runOnce(args []string) error {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	dir := fs.String("dir", ".", "repo path")
	_ = fs.Parse(args)

	abs, err := filepath.Abs(*dir)
	if err != nil {
		return err
	}
	cfg, err := config.LoadRepoConfig(abs)
	if err != nil {
		return err
	}
	st, err := store.Open(config.RepoDBPath(abs))
	if err != nil {
		return err
	}
	defer st.Close()

	var task *store.Task
	if fs.NArg() > 0 {
		task, err = st.GetTask(fs.Arg(0))
	} else {
		task, err = st.NextReadyTask()
	}
	if err != nil {
		return err
	}
	if task == nil {
		fmt.Println("No ready task found.")
		return nil
	}

	lockPath, _ := config.OllamaLockPath()
	eng := pipeline.NewEngine(abs, cfg, st, lockPath, func(ev pipeline.Event) {
		fmt.Printf("[%s] (%s) %s\n", ev.Time.Local().Format("15:04:05"), ev.Stage, ev.Message)
	})
	ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer cancel()
	return eng.ExecuteTask(ctx, task)
}

func runDoctor() {
	fmt.Println("Anvay Environment Doctor")
	fmt.Println("------------------------")
	for _, bin := range []string{"pi", "omp", "opencode", "claude", "agy", "ollama", "git", "caffeinate"} {
		if p, ok := driver.FindBinary(bin); ok {
			fmt.Printf("  [OK]   %-10s -> %s\n", bin, p)
		} else {
			fmt.Printf("  [MISS] %-10s\n", bin)
		}
	}
	fmt.Println("\nOllama Env:")
	for _, k := range []string{"OLLAMA_MAX_LOADED_MODELS", "OLLAMA_NUM_PARALLEL", "OLLAMA_CONTEXT_LENGTH", "OLLAMA_FLASH_ATTENTION", "OLLAMA_KV_CACHE_TYPE", "OLLAMA_NO_CLOUD"} {
		v := os.Getenv(k)
		if v == "" {
			v = "(unset in shell; check launchctl/Ollama app)"
		}
		fmt.Printf("  %-26s = %s\n", k, v)
	}
	if lp, err := config.OllamaLockPath(); err == nil {
		locked, holder := lock.Inspect(lp)
		if locked {
			fmt.Printf("\nOllama Lock: HELD (%+v)\n", holder)
		} else {
			fmt.Println("\nOllama Lock: free")
		}
	}
	if sp, err := config.SocketPath(); err == nil {
		fmt.Printf("Socket Path: %s\n", sp)
	}
	if cfgDir, err := config.GlobalConfigDir(); err == nil {
		fmt.Printf("Config Dir : %s\n", cfgDir)
	}
	fmt.Printf("Time       : %s\n", time.Now().Format(time.RFC3339))
}

func splitCSV(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func printUsage() {
	fmt.Print(`anvay (अन्वय) — Multi-harness, role-isolated TDD orchestrator

Usage:
  anvay                        Attach TUI to running daemon (or start background daemon paused)
  anvay start [--tui]          Start/resume 24x7 background daemon
  anvay stop                   Gracefully stop the background daemon
  anvay pause | resume         Pause or resume task execution
  anvay status [--json]        Inspect daemon, Ollama lock, and project queues
  anvay init [path]            Initialize .anvay/ + MCP/agent scaffolding & register
  anvay scaffold [--dir .]     Scaffold .mcp.json, opencode.json, AGENT_FLOW.md
  anvay mcp [--dir .]          Run stdio MCP server for pi/omp/opencode/claude/agy
  anvay project <list|enable|disable>
  anvay task <add|list|show|next|note|close|block|unblock> [--json]
  anvay lesson <add|list>      Capture & query module knowledge across sessions
  anvay run [--dir .] [id]     Execute one task directly in foreground
  anvay doctor                 Check pi, omp, opencode, claude, agy, ollama, git
`)
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "anvay: "+format+"\n", args...)
	os.Exit(1)
}
