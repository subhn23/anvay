package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/subhn23/anvay/internal/config"
	"github.com/subhn23/anvay/internal/lock"
	"github.com/subhn23/anvay/internal/pipeline"
	"github.com/subhn23/anvay/internal/store"
)

const maxLogRing = 300

// Server runs the 24x7 background execution loop and serves detachable TUI/CLI clients.
type Server struct {
	socketPath string
	pidPath    string
	lockPath   string

	mu            sync.Mutex
	state         RunState
	startedAt     time.Time
	activeProject string
	activeTaskID  string
	activeStage   string
	activeDriver  string
	activeModel   string
	stageStarted  time.Time
	logs          []pipeline.Event

	subscribers map[chan ServerMessage]struct{}
	wakeCh      chan struct{}
	cancelTask  context.CancelFunc
	stopOnce    sync.Once
	rootCtx     context.Context
	rootCancel  context.CancelFunc
	listener    net.Listener
	caffeinate  *exec.Cmd
}

type Options struct {
	StartPaused  bool
	PreventSleep bool
	SocketPath   string
	PIDPath      string
	LockPath     string
}

func NewServer(opts Options) (*Server, error) {
	if opts.SocketPath == "" {
		p, err := config.SocketPath()
		if err != nil {
			return nil, err
		}
		opts.SocketPath = p
	}
	if opts.PIDPath == "" {
		p, err := config.DaemonPIDPath()
		if err != nil {
			return nil, err
		}
		opts.PIDPath = p
	}
	if opts.LockPath == "" {
		p, err := config.OllamaLockPath()
		if err != nil {
			return nil, err
		}
		opts.LockPath = p
	}

	initState := StateRunning
	if opts.StartPaused {
		initState = StatePaused
	}

	ctx, cancel := context.WithCancel(context.Background())
	return &Server{
		socketPath:  opts.SocketPath,
		pidPath:     opts.PIDPath,
		lockPath:    opts.LockPath,
		state:       initState,
		startedAt:   time.Now().UTC(),
		subscribers: make(map[chan ServerMessage]struct{}),
		wakeCh:      make(chan struct{}, 4),
		rootCtx:     ctx,
		rootCancel:  cancel,
	}, nil
}

// Run starts the Unix socket server, recovers stale tasks, and runs the scheduler until stopped.
func (s *Server) Run(preventSleep bool) error {
	if err := os.MkdirAll(filepath.Dir(s.socketPath), 0o755); err != nil {
		return err
	}
	_ = os.Remove(s.socketPath)

	ln, err := net.Listen("unix", s.socketPath)
	if err != nil {
		return fmt.Errorf("listen %s: %w", s.socketPath, err)
	}
	s.listener = ln
	_ = os.WriteFile(s.pidPath, []byte(strconv.Itoa(os.Getpid())), 0o644)

	defer func() {
		s.stopCaffeinate()
		_ = ln.Close()
		_ = os.Remove(s.socketPath)
		_ = os.Remove(s.pidPath)
	}()

	s.recoverAllProjects()
	if preventSleep && runtime.GOOS == "darwin" {
		s.startCaffeinate()
	}

	go s.schedulerLoop()

	for {
		conn, err := ln.Accept()
		if err != nil {
			select {
			case <-s.rootCtx.Done():
				return nil
			default:
				if errors.Is(err, net.ErrClosed) {
					return nil
				}
				continue
			}
		}
		go s.ServeConn(conn)
	}
}

// ServeConn handles one client connection over any net.Conn (Unix socket or in-memory pipe).
func (s *Server) ServeConn(conn net.Conn) {
	s.handleConn(conn)
}

// StartScheduler starts task recovery and the background scheduler loop (useful for embedded/test runs).
func (s *Server) StartScheduler() {
	s.recoverAllProjects()
	go s.schedulerLoop()
}

func (s *Server) Shutdown() {
	s.stopOnce.Do(func() {
		s.mu.Lock()
		s.state = StateStopping
		cancelTask := s.cancelTask
		s.mu.Unlock()
		if cancelTask != nil {
			cancelTask()
		}
		s.appendAndBroadcastEvent(pipeline.Event{
			Kind:    "daemon",
			Time:    time.Now().UTC(),
			Stage:   "daemon",
			Message: "Daemon shutting down cleanly...",
		})
		s.broadcastSnapshot()
		s.rootCancel()
		if s.listener != nil {
			_ = s.listener.Close()
		}
	})
}

func (s *Server) startCaffeinate() {
	if path, err := exec.LookPath("caffeinate"); err == nil {
		cmd := exec.Command(path, "-i", "-s", "-w", strconv.Itoa(os.Getpid()))
		if err := cmd.Start(); err == nil {
			s.caffeinate = cmd
		}
	}
}

func (s *Server) stopCaffeinate() {
	if s.caffeinate != nil && s.caffeinate.Process != nil {
		_ = s.caffeinate.Process.Kill()
		_, _ = s.caffeinate.Process.Wait()
		s.caffeinate = nil
	}
}

func (s *Server) recoverAllProjects() {
	reg, err := config.LoadProjectsRegistry()
	if err != nil {
		return
	}
	for _, p := range reg.Projects {
		st, err := store.Open(config.RepoDBPath(p.Path))
		if err != nil {
			continue
		}
		n, err := st.RecoverStaleInProgress()
		_ = st.Close()
		if err == nil && n > 0 {
			s.appendAndBroadcastEvent(pipeline.Event{
				Time:    time.Now().UTC(),
				Project: p.Name,
				Stage:   "recover",
				Message: fmt.Sprintf("Recovered %d interrupted task(s) back to open", n),
			})
		}
	}
}

func (s *Server) schedulerLoop() {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-s.rootCtx.Done():
			return
		default:
		}

		s.mu.Lock()
		state := s.state
		s.mu.Unlock()

		if state == StateRunning {
			worked := s.runNextReadyAcrossProjects()
			if worked {
				continue
			}
		}

		select {
		case <-s.rootCtx.Done():
			return
		case <-s.wakeCh:
		case <-ticker.C:
		}
	}
}

func (s *Server) wake() {
	select {
	case s.wakeCh <- struct{}{}:
	default:
	}
}

func (s *Server) runNextReadyAcrossProjects() bool {
	reg, err := config.LoadProjectsRegistry()
	if err != nil {
		return false
	}
	for _, entry := range reg.Projects {
		if !entry.Enabled {
			continue
		}
		cfg, err := config.LoadRepoConfig(entry.Path)
		if err != nil {
			continue
		}
		st, err := store.Open(config.RepoDBPath(entry.Path))
		if err != nil {
			continue
		}
		task, err := st.NextReadyTask()
		if err != nil || task == nil {
			_ = st.Close()
			continue
		}

		s.executeOne(entry.Path, cfg, st, task)
		_ = st.Close()
		return true
	}
	return false
}

func (s *Server) executeOne(repoPath string, cfg *config.RepoConfig, st *store.Store, task *store.Task) {
	taskCtx, cancel := context.WithCancel(s.rootCtx)
	s.mu.Lock()
	s.activeProject = cfg.Project.Name
	s.activeTaskID = task.ID
	s.activeStage = "init"
	s.stageStarted = time.Now().UTC()
	s.cancelTask = cancel
	s.mu.Unlock()

	s.broadcastSnapshot()

	defer func() {
		cancel()
		s.mu.Lock()
		s.activeProject = ""
		s.activeTaskID = ""
		s.activeStage = ""
		s.activeDriver = ""
		s.activeModel = ""
		s.stageStarted = time.Time{}
		s.cancelTask = nil
		s.mu.Unlock()
		s.broadcastSnapshot()
	}()

	eng := pipeline.NewEngine(repoPath, cfg, st, s.lockPath, func(ev pipeline.Event) {
		s.mu.Lock()
		if ev.Stage != "" {
			if s.activeStage != ev.Stage {
				s.activeStage = ev.Stage
				s.stageStarted = time.Now().UTC()
			}
		}
		if ev.Driver != "" {
			s.activeDriver = ev.Driver
		}
		if ev.Model != "" {
			s.activeModel = ev.Model
		}
		s.mu.Unlock()

		s.appendAndBroadcastEvent(ev)
		if ev.Kind != pipeline.EventStageOutput {
			s.broadcastSnapshot()
		}
	})

	_ = eng.ExecuteTask(taskCtx, task)
}

func (s *Server) handleConn(conn net.Conn) {
	defer conn.Close()
	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	var subCh chan ServerMessage
	defer func() {
		if subCh != nil {
			s.removeSubscriber(subCh)
		}
	}()

	writeMsg := func(msg ServerMessage) error {
		b, err := json.Marshal(msg)
		if err != nil {
			return err
		}
		_, err = conn.Write(append(b, '\n'))
		return err
	}

	for scanner.Scan() {
		var req Request
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
			_ = writeMsg(ServerMessage{Type: "error", Error: err.Error()})
			continue
		}

		switch req.Action {
		case "status", "refresh":
			snap := s.buildSnapshot()
			_ = writeMsg(ServerMessage{Type: "snapshot", Snapshot: &snap})

		case "subscribe":
			if subCh == nil {
				subCh = s.addSubscriber()
				snap := s.buildSnapshot()
				if err := writeMsg(ServerMessage{Type: "snapshot", Snapshot: &snap}); err != nil {
					return
				}
				go func(ch chan ServerMessage) {
					for msg := range ch {
						if err := writeMsg(msg); err != nil {
							_ = conn.Close()
							return
						}
					}
				}(subCh)
			}

		case "resume":
			s.mu.Lock()
			if s.state != StateStopping {
				s.state = StateRunning
			}
			s.mu.Unlock()
			s.appendAndBroadcastEvent(pipeline.Event{Time: time.Now().UTC(), Stage: "daemon", Message: "Queue started / resumed"})
			s.broadcastSnapshot()
			s.wake()
			_ = writeMsg(ServerMessage{Type: "ack"})

		case "pause":
			s.mu.Lock()
			if s.state != StateStopping {
				s.state = StatePaused
			}
			s.mu.Unlock()
			s.appendAndBroadcastEvent(pipeline.Event{Time: time.Now().UTC(), Stage: "daemon", Message: "Queue paused (active stage finishes cleanly, or stop daemon to abort)"})
			s.broadcastSnapshot()
			_ = writeMsg(ServerMessage{Type: "ack"})

		case "stop":
			_ = writeMsg(ServerMessage{Type: "ack"})
			go s.Shutdown()
			return

		case "add_task":
			if err := s.handleAddTask(req); err != nil {
				_ = writeMsg(ServerMessage{Type: "error", Error: err.Error()})
			} else {
				s.broadcastSnapshot()
				s.wake()
				_ = writeMsg(ServerMessage{Type: "ack"})
			}

		case "unblock_task":
			if err := s.handleUnblockTask(req); err != nil {
				_ = writeMsg(ServerMessage{Type: "error", Error: err.Error()})
			} else {
				s.broadcastSnapshot()
				s.wake()
				_ = writeMsg(ServerMessage{Type: "ack"})
			}

		case "toggle_project":
			if err := config.SetProjectEnabled(req.Project, req.Enabled); err != nil {
				_ = writeMsg(ServerMessage{Type: "error", Error: err.Error()})
			} else {
				s.broadcastSnapshot()
				s.wake()
				_ = writeMsg(ServerMessage{Type: "ack"})
			}

		case "run_task":
			go s.handleRunSpecificTask(req)
			_ = writeMsg(ServerMessage{Type: "ack"})

		default:
			_ = writeMsg(ServerMessage{Type: "error", Error: "unknown action: " + req.Action})
		}
	}
}

func (s *Server) handleAddTask(req Request) error {
	repoPath, err := resolveProjectPath(req.Project)
	if err != nil {
		return err
	}
	st, err := store.Open(config.RepoDBPath(repoPath))
	if err != nil {
		return err
	}
	defer st.Close()

	t, err := st.CreateTask(store.CreateTaskInput{
		Title:       req.Title,
		Description: req.Desc,
		Module:      req.Module,
		Priority:    req.Priority,
		Driver:      req.Driver,
		DependsOn:   req.DependsOn,
	})
	if err != nil {
		return err
	}
	s.appendAndBroadcastEvent(pipeline.Event{
		Time:    time.Now().UTC(),
		Project: req.Project,
		TaskID:  t.ID,
		Stage:   "queue",
		Message: fmt.Sprintf("Added task %s: %s", t.ID, t.Title),
	})
	return nil
}

func (s *Server) handleUnblockTask(req Request) error {
	repoPath, err := resolveProjectPath(req.Project)
	if err != nil {
		return err
	}
	st, err := store.Open(config.RepoDBPath(repoPath))
	if err != nil {
		return err
	}
	defer st.Close()
	if err := st.ReopenTask(req.TaskID); err != nil {
		return err
	}
	s.appendAndBroadcastEvent(pipeline.Event{
		Time:    time.Now().UTC(),
		Project: req.Project,
		TaskID:  req.TaskID,
		Stage:   "queue",
		Message: fmt.Sprintf("Reopened task %s", req.TaskID),
	})
	return nil
}

func (s *Server) handleRunSpecificTask(req Request) {
	s.mu.Lock()
	busy := s.activeTaskID != ""
	s.mu.Unlock()
	if busy {
		s.appendAndBroadcastEvent(pipeline.Event{Time: time.Now().UTC(), Message: "Cannot run task directly while another task is active"})
		return
	}
	repoPath, err := resolveProjectPath(req.Project)
	if err != nil {
		return
	}
	cfg, err := config.LoadRepoConfig(repoPath)
	if err != nil {
		return
	}
	st, err := store.Open(config.RepoDBPath(repoPath))
	if err != nil {
		return
	}
	defer st.Close()
	task, err := st.GetTask(req.TaskID)
	if err != nil {
		return
	}
	if task.Status == store.StatusBlocked {
		_ = st.ReopenTask(task.ID)
		task, _ = st.GetTask(task.ID)
	}
	if task.Status == store.StatusOpen {
		s.executeOne(repoPath, cfg, st, task)
	}
}

func resolveProjectPath(nameOrPath string) (string, error) {
	reg, err := config.LoadProjectsRegistry()
	if err != nil {
		return "", err
	}
	for _, p := range reg.Projects {
		if strings.EqualFold(p.Name, nameOrPath) || p.Path == nameOrPath {
			return p.Path, nil
		}
	}
	return "", fmt.Errorf("project %q not found", nameOrPath)
}

func (s *Server) buildSnapshot() Snapshot {
	s.mu.Lock()
	snap := Snapshot{
		PID:           os.Getpid(),
		State:         s.state,
		StartedAt:     s.startedAt,
		ActiveProject: s.activeProject,
		ActiveTaskID:  s.activeTaskID,
		ActiveStage:   s.activeStage,
		ActiveDriver:  s.activeDriver,
		ActiveModel:   s.activeModel,
		StageStarted:  s.stageStarted,
		Logs:          append([]pipeline.Event(nil), s.logs...),
	}
	s.mu.Unlock()

	locked, holder := lock.Inspect(s.lockPath)
	snap.OllamaLocked = locked
	snap.OllamaHolder = holder

	reg, err := config.LoadProjectsRegistry()
	if err == nil {
		for _, entry := range reg.Projects {
			ps := ProjectSnapshot{Entry: entry}
			if cfg, err := config.LoadRepoConfig(entry.Path); err != nil {
				ps.Error = err.Error()
			} else {
				ps.Config = cfg
			}
			if st, err := store.Open(config.RepoDBPath(entry.Path)); err != nil {
				if ps.Error == "" {
					ps.Error = err.Error()
				}
			} else {
				tasks, _ := st.ListTasks("all")
				runs, _ := st.ListRuns("", 25)
				ps.Tasks = tasks
				ps.RecentRuns = runs
				_ = st.Close()
			}
			if ps.Tasks == nil {
				ps.Tasks = []store.Task{}
			}
			snap.Projects = append(snap.Projects, ps)
		}
	}
	if snap.Projects == nil {
		snap.Projects = []ProjectSnapshot{}
	}
	if snap.Logs == nil {
		snap.Logs = []pipeline.Event{}
	}
	return snap
}

func (s *Server) appendAndBroadcastEvent(ev pipeline.Event) {
	s.mu.Lock()
	s.logs = append(s.logs, ev)
	if len(s.logs) > maxLogRing {
		s.logs = s.logs[len(s.logs)-maxLogRing:]
	}
	subs := make([]chan ServerMessage, 0, len(s.subscribers))
	for ch := range s.subscribers {
		subs = append(subs, ch)
	}
	s.mu.Unlock()

	msg := ServerMessage{Type: "event", Event: &ev}
	for _, ch := range subs {
		select {
		case ch <- msg:
		default:
		}
	}
}

func (s *Server) broadcastSnapshot() {
	snap := s.buildSnapshot()
	s.mu.Lock()
	subs := make([]chan ServerMessage, 0, len(s.subscribers))
	for ch := range s.subscribers {
		subs = append(subs, ch)
	}
	s.mu.Unlock()

	msg := ServerMessage{Type: "snapshot", Snapshot: &snap}
	for _, ch := range subs {
		select {
		case ch <- msg:
		default:
		}
	}
}

func (s *Server) addSubscriber() chan ServerMessage {
	ch := make(chan ServerMessage, 64)
	s.mu.Lock()
	s.subscribers[ch] = struct{}{}
	s.mu.Unlock()
	return ch
}

func (s *Server) removeSubscriber(ch chan ServerMessage) {
	s.mu.Lock()
	if _, ok := s.subscribers[ch]; ok {
		delete(s.subscribers, ch)
		close(ch)
	}
	s.mu.Unlock()
}
