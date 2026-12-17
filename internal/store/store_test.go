package store

import (
	"path/filepath"
	"testing"
)

func TestStoreTaskLifecycleAndDependencies(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "tasks.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer st.Close()

	t1, err := st.CreateTask(CreateTaskInput{Title: "First", Module: "core", Priority: 2})
	if err != nil {
		t.Fatalf("CreateTask t1: %v", err)
	}
	t2, err := st.CreateTask(CreateTaskInput{Title: "Second depends on First", Module: "core", Priority: 1, DependsOn: []string{t1.ID}})
	if err != nil {
		t.Fatalf("CreateTask t2: %v", err)
	}

	// Even though t2 has higher priority (1), it depends on t1 so NextReadyTask must return t1.
	next, err := st.NextReadyTask()
	if err != nil {
		t.Fatalf("NextReadyTask: %v", err)
	}
	if next == nil || next.ID != t1.ID {
		t.Fatalf("expected %s next, got %+v", t1.ID, next)
	}

	if err := st.ClaimTask(t1.ID); err != nil {
		t.Fatalf("ClaimTask: %v", err)
	}
	// Interrupted daemon recovery resets in_progress -> open.
	recovered, err := st.RecoverStaleInProgress()
	if err != nil || recovered != 1 {
		t.Fatalf("RecoverStaleInProgress: recovered=%d err=%v", recovered, err)
	}

	if err := st.ClaimTask(t1.ID); err != nil {
		t.Fatalf("re-ClaimTask: %v", err)
	}
	if err := st.CompleteTask(t1.ID, "abc1234"); err != nil {
		t.Fatalf("CompleteTask: %v", err)
	}

	next, err = st.NextReadyTask()
	if err != nil {
		t.Fatalf("NextReadyTask after t1 done: %v", err)
	}
	if next == nil || next.ID != t2.ID {
		t.Fatalf("expected %s unlocked after %s done, got %+v", t2.ID, t1.ID, next)
	}

	if err := st.BlockTask(t2.ID, "red gate vacuous"); err != nil {
		t.Fatalf("BlockTask: %v", err)
	}
	got, _ := st.GetTask(t2.ID)
	if got.Status != StatusBlocked {
		t.Fatalf("expected blocked, got %s", got.Status)
	}
	if err := st.ReopenTask(t2.ID); err != nil {
		t.Fatalf("ReopenTask: %v", err)
	}
	got, _ = st.GetTask(t2.ID)
	if got.Status != StatusOpen {
		t.Fatalf("expected open after ReopenTask, got %s", got.Status)
	}

	if err := st.AppendTaskNote(t2.ID, "handover note 1"); err != nil {
		t.Fatalf("AppendTaskNote: %v", err)
	}
	got, _ = st.GetTask(t2.ID)
	if got.BlockedNote != "handover note 1" {
		t.Fatalf("expected handover note, got %q", got.BlockedNote)
	}

	if _, err := st.AddLesson("core", t1.ID, "Never use float64 for currency"); err != nil {
		t.Fatalf("AddLesson: %v", err)
	}
	lessons, err := st.ListLessons("core", 10)
	if err != nil || len(lessons) != 1 {
		t.Fatalf("ListLessons: len=%d err=%v", len(lessons), err)
	}
}
