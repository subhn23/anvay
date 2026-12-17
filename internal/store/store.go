package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

type TaskStatus string

const (
	StatusOpen       TaskStatus = "open"
	StatusInProgress TaskStatus = "in_progress"
	StatusDone       TaskStatus = "done"
	StatusBlocked    TaskStatus = "blocked"
)

type StageName string

const (
	StageContract StageName = "contract"
	StageRed      StageName = "red"
	StageGreen    StageName = "green"
	StageAudit    StageName = "audit"
	StageCommit   StageName = "commit"
)

// Task is a single unit of modular work in .anvay/tasks.db.
type Task struct {
	ID           string     `json:"id"`
	Seq          int        `json:"seq"`
	Title        string     `json:"title"`
	Description  string     `json:"description"`
	Module       string     `json:"module"`
	Status       TaskStatus `json:"status"`
	Priority     int        `json:"priority"`
	TargetFiles  []string   `json:"target_files"`
	TestFiles    []string   `json:"test_files"`
	ContractPath string     `json:"contract_path"`
	DependsOn    []string   `json:"depends_on"`
	Driver       string     `json:"driver,omitempty"` // optional per-task driver override
	Attempts     int        `json:"attempts"`
	CurrentStage string     `json:"current_stage,omitempty"`
	Branch       string     `json:"branch,omitempty"`
	CommitSHA    string     `json:"commit_sha,omitempty"`
	BlockedNote  string     `json:"blocked_note,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at"`
}

// RunRecord records a single pipeline or stage execution for auditability.
type RunRecord struct {
	ID         int64     `json:"id"`
	TaskID     string    `json:"task_id"`
	Stage      string    `json:"stage"`
	Driver     string    `json:"driver"`
	Model      string    `json:"model"`
	Outcome    string    `json:"outcome"` // passed | failed | error
	Summary    string    `json:"summary"`
	DurationMs int64     `json:"duration_ms"`
	CreatedAt  time.Time `json:"created_at"`
}

// Lesson captures reusable module/project knowledge across isolated agent sessions.
type Lesson struct {
	ID        int64     `json:"id"`
	Module    string    `json:"module"`
	TaskID    string    `json:"task_id,omitempty"`
	Content   string    `json:"content"`
	CreatedAt time.Time `json:"created_at"`
}
type Store struct {
	db *sql.DB
}

func Open(dbPath string) (*Store, error) {
	db, err := sql.Open("sqlite", dbPath+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)")
	if err != nil {
		return nil, err
	}
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *Store) migrate() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS tasks (
			id TEXT PRIMARY KEY,
			seq INTEGER NOT NULL,
			title TEXT NOT NULL,
			description TEXT NOT NULL DEFAULT '',
			module TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT 'open',
			priority INTEGER NOT NULL DEFAULT 10,
			target_files TEXT NOT NULL DEFAULT '[]',
			test_files TEXT NOT NULL DEFAULT '[]',
			contract_path TEXT NOT NULL DEFAULT '',
			depends_on TEXT NOT NULL DEFAULT '[]',
			driver TEXT NOT NULL DEFAULT '',
			attempts INTEGER NOT NULL DEFAULT 0,
			current_stage TEXT NOT NULL DEFAULT '',
			branch TEXT NOT NULL DEFAULT '',
			commit_sha TEXT NOT NULL DEFAULT '',
			blocked_note TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS runs (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			task_id TEXT NOT NULL,
			stage TEXT NOT NULL,
			driver TEXT NOT NULL,
			model TEXT NOT NULL,
			outcome TEXT NOT NULL,
			summary TEXT NOT NULL DEFAULT '',
			duration_ms INTEGER NOT NULL DEFAULT 0,
			created_at TEXT NOT NULL,
			FOREIGN KEY(task_id) REFERENCES tasks(id) ON DELETE CASCADE
		);`,
		`CREATE TABLE IF NOT EXISTS lessons (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			module TEXT NOT NULL DEFAULT '',
			task_id TEXT NOT NULL DEFAULT '',
			content TEXT NOT NULL,
			created_at TEXT NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_tasks_status_prio ON tasks(status, priority, seq);`,
		`CREATE INDEX IF NOT EXISTS idx_runs_task ON runs(task_id, id DESC);`,
		`CREATE INDEX IF NOT EXISTS idx_lessons_module ON lessons(module, id DESC);`,
	}
	for _, stmt := range stmts {
		if _, err := s.db.Exec(stmt); err != nil {
			return fmt.Errorf("migrate sqlite: %w", err)
		}
	}
	return nil
}

type CreateTaskInput struct {
	ID          string
	Title       string
	Description string
	Module      string
	Priority    int
	TargetFiles []string
	TestFiles   []string
	DependsOn   []string
	Driver      string
}

func (s *Store) CreateTask(in CreateTaskInput) (*Task, error) {
	if strings.TrimSpace(in.Title) == "" {
		return nil, fmt.Errorf("task title is required")
	}
	var maxSeq sql.NullInt64
	if err := s.db.QueryRow(`SELECT MAX(seq) FROM tasks`).Scan(&maxSeq); err != nil {
		return nil, err
	}
	seq := int(maxSeq.Int64) + 1
	id := strings.TrimSpace(in.ID)
	if id == "" {
		id = fmt.Sprintf("T-%03d", seq)
	}
	prio := in.Priority
	if prio <= 0 {
		prio = 10
	}
	now := time.Now().UTC()

	t := &Task{
		ID:          id,
		Seq:         seq,
		Title:       strings.TrimSpace(in.Title),
		Description: strings.TrimSpace(in.Description),
		Module:      strings.TrimSpace(in.Module),
		Status:      StatusOpen,
		Priority:    prio,
		TargetFiles: nonNilSlice(in.TargetFiles),
		TestFiles:   nonNilSlice(in.TestFiles),
		DependsOn:   nonNilSlice(in.DependsOn),
		Driver:      strings.TrimSpace(in.Driver),
		CreatedAt:   now,
		UpdatedAt:   now,
	}

	_, err := s.db.Exec(
		`INSERT INTO tasks (id, seq, title, description, module, status, priority, target_files, test_files, contract_path, depends_on, driver, attempts, current_stage, branch, commit_sha, blocked_note, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		t.ID, t.Seq, t.Title, t.Description, t.Module, string(t.Status), t.Priority,
		mustJSON(t.TargetFiles), mustJSON(t.TestFiles), t.ContractPath,
		mustJSON(t.DependsOn), t.Driver, t.Attempts, t.CurrentStage, t.Branch,
		t.CommitSHA, t.BlockedNote, now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano),
	)
	if err != nil {
		return nil, err
	}
	return t, nil
}

func (s *Store) GetTask(id string) (*Task, error) {
	row := s.db.QueryRow(`SELECT id, seq, title, description, module, status, priority, target_files, test_files, contract_path, depends_on, driver, attempts, current_stage, branch, commit_sha, blocked_note, created_at, updated_at FROM tasks WHERE id = ?`, id)
	return scanTask(row)
}

func (s *Store) ListTasks(statusFilter string) ([]Task, error) {
	query := `SELECT id, seq, title, description, module, status, priority, target_files, test_files, contract_path, depends_on, driver, attempts, current_stage, branch, commit_sha, blocked_note, created_at, updated_at FROM tasks`
	var args []any
	if statusFilter != "" && statusFilter != "all" {
		query += ` WHERE status = ?`
		args = append(args, statusFilter)
	}
	query += ` ORDER BY priority ASC, seq ASC`

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var tasks []Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		tasks = append(tasks, *t)
	}
	return tasks, rows.Err()
}

// NextReadyTask returns the highest-priority open task whose dependencies are all done.
func (s *Store) NextReadyTask() (*Task, error) {
	all, err := s.ListTasks("all")
	if err != nil {
		return nil, err
	}
	doneSet := make(map[string]bool, len(all))
	for _, t := range all {
		if t.Status == StatusDone {
			doneSet[t.ID] = true
		}
	}
	for i := range all {
		t := &all[i]
		if t.Status != StatusOpen {
			continue
		}
		ready := true
		for _, dep := range t.DependsOn {
			if !doneSet[dep] {
				ready = false
				break
			}
		}
		if ready {
			return t, nil
		}
	}
	return nil, nil
}

func (s *Store) ClaimTask(id string) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	res, err := s.db.Exec(
		`UPDATE tasks SET status = ?, attempts = attempts + 1, updated_at = ? WHERE id = ? AND status = ?`,
		string(StatusInProgress), now, id, string(StatusOpen),
	)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("task %s is not open to claim", id)
	}
	return nil
}

func (s *Store) UpdateStage(id, stage, branch, contractPath string) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err := s.db.Exec(
		`UPDATE tasks SET current_stage = ?, branch = COALESCE(NULLIF(?, ''), branch), contract_path = COALESCE(NULLIF(?, ''), contract_path), updated_at = ? WHERE id = ?`,
		stage, branch, contractPath, now, id,
	)
	return err
}

func (s *Store) CompleteTask(id, commitSHA string) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err := s.db.Exec(
		`UPDATE tasks SET status = ?, current_stage = 'done', commit_sha = ?, blocked_note = '', updated_at = ? WHERE id = ?`,
		string(StatusDone), commitSHA, now, id,
	)
	return err
}

func (s *Store) BlockTask(id, reason string) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err := s.db.Exec(
		`UPDATE tasks SET status = ?, blocked_note = ?, updated_at = ? WHERE id = ?`,
		string(StatusBlocked), reason, now, id,
	)
	return err
}

func (s *Store) ReopenTask(id string) error {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err := s.db.Exec(
		`UPDATE tasks SET status = ?, current_stage = '', blocked_note = '', updated_at = ? WHERE id = ?`,
		string(StatusOpen), now, id,
	)
	return err
}

// RecoverStaleInProgress resets any in_progress tasks back to open after an unclean daemon exit.
func (s *Store) RecoverStaleInProgress() (int64, error) {
	now := time.Now().UTC().Format(time.RFC3339Nano)
	res, err := s.db.Exec(
		`UPDATE tasks SET status = ?, current_stage = '', updated_at = ? WHERE status = ?`,
		string(StatusOpen), now, string(StatusInProgress),
	)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *Store) AddRun(rec RunRecord) error {
	if rec.CreatedAt.IsZero() {
		rec.CreatedAt = time.Now().UTC()
	}
	_, err := s.db.Exec(
		`INSERT INTO runs (task_id, stage, driver, model, outcome, summary, duration_ms, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		rec.TaskID, rec.Stage, rec.Driver, rec.Model, rec.Outcome, rec.Summary, rec.DurationMs, rec.CreatedAt.Format(time.RFC3339Nano),
	)
	return err
}

func (s *Store) ListRuns(taskID string, limit int) ([]RunRecord, error) {
	if limit <= 0 {
		limit = 20
	}
	var rows *sql.Rows
	var err error
	if taskID != "" {
		rows, err = s.db.Query(`SELECT id, task_id, stage, driver, model, outcome, summary, duration_ms, created_at FROM runs WHERE task_id = ? ORDER BY id DESC LIMIT ?`, taskID, limit)
	} else {
		rows, err = s.db.Query(`SELECT id, task_id, stage, driver, model, outcome, summary, duration_ms, created_at FROM runs ORDER BY id DESC LIMIT ?`, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []RunRecord
	for rows.Next() {
		var r RunRecord
		var ts string
		if err := rows.Scan(&r.ID, &r.TaskID, &r.Stage, &r.Driver, &r.Model, &r.Outcome, &r.Summary, &r.DurationMs, &ts); err != nil {
			return nil, err
		}
		r.CreatedAt, _ = time.Parse(time.RFC3339Nano, ts)
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) AppendTaskNote(id, note string) error {
	t, err := s.GetTask(id)
	if err != nil {
		return err
	}
	combined := strings.TrimSpace(t.BlockedNote)
	if combined != "" {
		combined += "\n"
	}
	combined += strings.TrimSpace(note)
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err = s.db.Exec(`UPDATE tasks SET blocked_note = ?, updated_at = ? WHERE id = ?`, combined, now, id)
	return err
}

func (s *Store) AddLesson(module, taskID, content string) (*Lesson, error) {
	content = strings.TrimSpace(content)
	if content == "" {
		return nil, fmt.Errorf("lesson content is required")
	}
	now := time.Now().UTC()
	res, err := s.db.Exec(
		`INSERT INTO lessons (module, task_id, content, created_at) VALUES (?, ?, ?, ?)`,
		strings.TrimSpace(module), strings.TrimSpace(taskID), content, now.Format(time.RFC3339Nano),
	)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	return &Lesson{
		ID:        id,
		Module:    strings.TrimSpace(module),
		TaskID:    strings.TrimSpace(taskID),
		Content:   content,
		CreatedAt: now,
	}, nil
}

func (s *Store) ListLessons(module string, limit int) ([]Lesson, error) {
	if limit <= 0 {
		limit = 20
	}
	var rows *sql.Rows
	var err error
	if strings.TrimSpace(module) != "" {
		rows, err = s.db.Query(`SELECT id, module, task_id, content, created_at FROM lessons WHERE module = ? OR module = '' ORDER BY id DESC LIMIT ?`, strings.TrimSpace(module), limit)
	} else {
		rows, err = s.db.Query(`SELECT id, module, task_id, content, created_at FROM lessons ORDER BY id DESC LIMIT ?`, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Lesson
	for rows.Next() {
		var l Lesson
		var ts string
		if err := rows.Scan(&l.ID, &l.Module, &l.TaskID, &l.Content, &ts); err != nil {
			return nil, err
		}
		l.CreatedAt, _ = time.Parse(time.RFC3339Nano, ts)
		out = append(out, l)
	}
	return out, rows.Err()
}

type scanner interface {
	Scan(dest ...any) error
}

func scanTask(row scanner) (*Task, error) {
	var t Task
	var status, targetJSON, testJSON, depsJSON, createdStr, updatedStr string
	if err := row.Scan(
		&t.ID, &t.Seq, &t.Title, &t.Description, &t.Module, &status, &t.Priority,
		&targetJSON, &testJSON, &t.ContractPath, &depsJSON, &t.Driver, &t.Attempts,
		&t.CurrentStage, &t.Branch, &t.CommitSHA, &t.BlockedNote, &createdStr, &updatedStr,
	); err != nil {
		return nil, err
	}
	t.Status = TaskStatus(status)
	_ = json.Unmarshal([]byte(targetJSON), &t.TargetFiles)
	_ = json.Unmarshal([]byte(testJSON), &t.TestFiles)
	_ = json.Unmarshal([]byte(depsJSON), &t.DependsOn)
	t.TargetFiles = nonNilSlice(t.TargetFiles)
	t.TestFiles = nonNilSlice(t.TestFiles)
	t.DependsOn = nonNilSlice(t.DependsOn)
	t.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdStr)
	t.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updatedStr)
	return &t, nil
}

func mustJSON(v []string) string {
	b, _ := json.Marshal(nonNilSlice(v))
	return string(b)
}

func nonNilSlice(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}
