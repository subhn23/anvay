package daemon

import (
	"time"

	"github.com/subhn23/anvay/internal/config"
	"github.com/subhn23/anvay/internal/lock"
	"github.com/subhn23/anvay/internal/pipeline"
	"github.com/subhn23/anvay/internal/store"
)

type RunState string

const (
	StateIdle    RunState = "idle"
	StateRunning RunState = "running"
	StatePaused  RunState = "paused"
	StateStopping RunState = "stopping"
)

// Request is sent by CLI/TUI clients over the Unix socket (NDJSON).
type Request struct {
	Action    string   `json:"action"` // subscribe | status | resume | pause | stop | run_task | add_task | unblock_task | toggle_project | refresh
	Project   string   `json:"project,omitempty"`
	TaskID    string   `json:"task_id,omitempty"`
	Title     string   `json:"title,omitempty"`
	Module    string   `json:"module,omitempty"`
	Desc      string   `json:"desc,omitempty"`
	Driver    string   `json:"driver,omitempty"`
	Priority  int      `json:"priority,omitempty"`
	Enabled   bool     `json:"enabled,omitempty"`
	DependsOn []string `json:"depends_on,omitempty"`
}

// ProjectSnapshot captures a registered project and its ordered tasks.
type ProjectSnapshot struct {
	Entry      config.ProjectEntry `json:"entry"`
	Config     *config.RepoConfig  `json:"config,omitempty"`
	Tasks      []store.Task        `json:"tasks"`
	RecentRuns []store.RunRecord   `json:"recent_runs,omitempty"`
	Error      string              `json:"error,omitempty"`
}

// Snapshot is the full daemon state sent on connect and state changes.
type Snapshot struct {
	PID           int               `json:"pid"`
	State         RunState          `json:"state"`
	StartedAt     time.Time         `json:"started_at"`
	ActiveProject string            `json:"active_project,omitempty"`
	ActiveTaskID  string            `json:"active_task_id,omitempty"`
	ActiveStage   string            `json:"active_stage,omitempty"`
	ActiveDriver  string            `json:"active_driver,omitempty"`
	ActiveModel   string            `json:"active_model,omitempty"`
	StageStarted  time.Time         `json:"stage_started,omitempty"`
	OllamaLocked  bool              `json:"ollama_locked"`
	OllamaHolder  *lock.Holder      `json:"ollama_holder,omitempty"`
	Projects      []ProjectSnapshot `json:"projects"`
	Logs          []pipeline.Event  `json:"logs"`
}

// ServerMessage wraps either a Snapshot or a live pipeline Event.
type ServerMessage struct {
	Type     string          `json:"type"` // snapshot | event | ack | error
	Snapshot *Snapshot       `json:"snapshot,omitempty"`
	Event    *pipeline.Event `json:"event,omitempty"`
	Error    string          `json:"error,omitempty"`
}
