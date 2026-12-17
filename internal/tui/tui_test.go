package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/subhn23/anvay/internal/config"
	"github.com/subhn23/anvay/internal/daemon"
	"github.com/subhn23/anvay/internal/store"
)

func TestTUISerialStepperAndDetachOnly(t *testing.T) {
	subCh := make(chan daemon.ServerMessage, 4)
	subCh <- daemon.ServerMessage{
		Type: "snapshot",
		Snapshot: &daemon.Snapshot{
			PID:           4242,
			State:         daemon.StateRunning,
			ActiveProject: "visilearn",
			ActiveTaskID:  "T-001",
			ActiveStage:   "green",
			ActiveDriver:  "pi",
			ActiveModel:   "mimo-v2.6:9b",
			OllamaLocked:  true,
			Projects: []daemon.ProjectSnapshot{
				{
					Entry: config.ProjectEntry{Name: "visilearn", Enabled: true},
					Tasks: []store.Task{
						{ID: "T-001", Title: "Flag extra args", Status: store.StatusInProgress},
						{ID: "T-002", Title: "Direction-aware layout", Status: store.StatusOpen, DependsOn: []string{"T-001"}},
					},
				},
			},
		},
	}

	closed := false
	m := NewModel(nil, subCh, func() { closed = true })
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 34})
	m = updated.(Model)
	updated, _ = m.Update(daemonMsg(<-subCh))
	m = updated.(Model)

	view := m.View()
	for _, want := range []string{"ANVAY", "RUNNING", "0. Contract", "1. Red", "2. Green", "3. Audit", "4. Commit", "visilearn", "T-001", "T-002"} {
		if !strings.Contains(view, want) {
			t.Fatalf("expected TUI view to contain %q\nView:\n%s", want, view)
		}
	}

	// Pressing 'q' opens Detach vs Stop modal.
	updated, _ = m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'q'}})
	m = updated.(Model)
	modalView := m.View()
	if !strings.Contains(modalView, "Detach UI only") || !strings.Contains(modalView, "Stop entire process") {
		t.Fatalf("expected exit choice modal, got:\n%s", modalView)
	}

	// Pressing 'd' chooses DetachOnly and preserves daemon.
	updated, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}})
	m = updated.(Model)
	if m.ExitChoice != ExitDetachOnly || !closed || cmd == nil {
		t.Fatalf("expected ExitDetachOnly + closed subscriber + quit cmd")
	}
}
