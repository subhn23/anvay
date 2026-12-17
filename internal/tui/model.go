package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/subhn23/anvay/internal/config"
	"github.com/subhn23/anvay/internal/daemon"
	"github.com/subhn23/anvay/internal/pipeline"
	"github.com/subhn23/anvay/internal/store"
)

type ExitChoice int

const (
	ExitNone ExitChoice = iota
	ExitDetachOnly
	ExitStopDaemon
)

type modalMode int

const (
	modalNone modalMode = iota
	modalExit
	modalAddTask
)

type daemonMsg daemon.ServerMessage
type daemonClosedMsg struct{}
type tickMsg time.Time

// Model is the Bubble Tea UI attached to the background anvay daemon.
type Model struct {
	client  *daemon.Client
	subCh   <-chan daemon.ServerMessage
	closeFn func()

	snap        daemon.Snapshot
	events      []pipeline.Event
	selectedPrj int
	selectedTsk int
	activeTab   int // 0=Live, 1=Contract, 2=Diff, 3=Runs&Config

	width  int
	height int

	spinner  spinner.Model
	viewport viewport.Model

	modal      modalMode
	inputs     []textinput.Model
	inputFocus int
	statusMsg  string

	ExitChoice ExitChoice
	DaemonPID  int
}

var serialStages = []struct {
	key   string
	label string
}{
	{string(store.StageContract), "0. Contract"},
	{string(store.StageRed), "1. Red"},
	{string(store.StageGreen), "2. Green"},
	{string(store.StageAudit), "3. Audit"},
	{string(store.StageCommit), "4. Commit"},
}

func NewModel(client *daemon.Client, subCh <-chan daemon.ServerMessage, closeFn func()) Model {
	sp := spinner.New()
	sp.Spinner = spinner.Dot
	sp.Style = lipgloss.NewStyle().Foreground(colorAmber)

	vp := viewport.New(60, 14)

	inputs := make([]textinput.Model, 4)
	inputs[0] = textinput.New()
	inputs[0].Placeholder = "Task title (required)"
	inputs[0].Focus()
	inputs[1] = textinput.New()
	inputs[1].Placeholder = "Module name (e.g. parser, studio, auth)"
	inputs[2] = textinput.New()
	inputs[2].Placeholder = "Short description / acceptance criteria"
	inputs[3] = textinput.New()
	inputs[3].Placeholder = "Driver override (optional: pi | omp | opencode | claude | agy)"

	return Model{
		client:   client,
		subCh:    subCh,
		closeFn:  closeFn,
		spinner:  sp,
		viewport: vp,
		inputs:   inputs,
	}
}

func (m Model) Init() tea.Cmd {
	return tea.Batch(
		m.spinner.Tick,
		waitDaemonMsg(m.subCh),
		tickEverySecond(),
	)
}

func waitDaemonMsg(ch <-chan daemon.ServerMessage) tea.Cmd {
	return func() tea.Msg {
		msg, ok := <-ch
		if !ok {
			return daemonClosedMsg{}
		}
		return daemonMsg(msg)
	}
}

func tickEverySecond() tea.Cmd {
	return tea.Tick(time.Second, func(t time.Time) tea.Msg {
		return tickMsg(t)
	})
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd

	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.resizeViewport()
		m.syncViewportContent()

	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		cmds = append(cmds, cmd)

	case tickMsg:
		cmds = append(cmds, tickEverySecond())

	case daemonClosedMsg:
		m.statusMsg = "Disconnected from daemon."
		if m.ExitChoice == ExitNone {
			m.ExitChoice = ExitDetachOnly
		}
		return m, tea.Quit

	case daemonMsg:
		sm := daemon.ServerMessage(msg)
		switch sm.Type {
		case "snapshot":
			if sm.Snapshot != nil {
				m.snap = *sm.Snapshot
				m.DaemonPID = m.snap.PID
				if len(m.events) == 0 && len(m.snap.Logs) > 0 {
					m.events = append([]pipeline.Event(nil), m.snap.Logs...)
				}
				m.clampSelections()
				m.syncViewportContent()
			}
		case "event":
			if sm.Event != nil {
				m.events = append(m.events, *sm.Event)
				if len(m.events) > 400 {
					m.events = m.events[len(m.events)-400:]
				}
				if sm.Event.Stage != "" {
					m.snap.ActiveStage = sm.Event.Stage
				}
				if sm.Event.Driver != "" {
					m.snap.ActiveDriver = sm.Event.Driver
				}
				if sm.Event.Model != "" {
					m.snap.ActiveModel = sm.Event.Model
				}
				if m.activeTab == 0 {
					m.syncViewportContent()
					m.viewport.GotoBottom()
				}
			}
		case "error":
			m.statusMsg = "Error: " + sm.Error
		}
		cmds = append(cmds, waitDaemonMsg(m.subCh))

	case tea.KeyMsg:
		if m.modal == modalExit {
			return m.handleExitModalKey(msg)
		}
		if m.modal == modalAddTask {
			return m.handleAddTaskModalKey(msg)
		}
		return m.handleMainKey(msg)
	}

	return m, tea.Batch(cmds...)
}

func (m Model) handleExitModalKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "d", "D":
		m.ExitChoice = ExitDetachOnly
		if m.closeFn != nil {
			m.closeFn()
		}
		return m, tea.Quit
	case "s", "S", "x", "X":
		m.ExitChoice = ExitStopDaemon
		_, _ = m.client.Send(daemon.Request{Action: "stop"})
		if m.closeFn != nil {
			m.closeFn()
		}
		return m, tea.Quit
	case "c", "C", "esc":
		m.modal = modalNone
	}
	return m, nil
}

func (m Model) handleAddTaskModalKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.modal = modalNone
		return m, nil
	case "tab", "down":
		m.inputs[m.inputFocus].Blur()
		m.inputFocus = (m.inputFocus + 1) % len(m.inputs)
		m.inputs[m.inputFocus].Focus()
		return m, nil
	case "shift+tab", "up":
		m.inputs[m.inputFocus].Blur()
		m.inputFocus = (m.inputFocus - 1 + len(m.inputs)) % len(m.inputs)
		m.inputs[m.inputFocus].Focus()
		return m, nil
	case "enter":
		if m.inputFocus < len(m.inputs)-1 {
			m.inputs[m.inputFocus].Blur()
			m.inputFocus++
			m.inputs[m.inputFocus].Focus()
			return m, nil
		}
		title := strings.TrimSpace(m.inputs[0].Value())
		if title == "" {
			m.statusMsg = "Task title is required"
			return m, nil
		}
		prj := m.currentProjectName()
		if prj == "" {
			m.statusMsg = "No registered project selected"
			m.modal = modalNone
			return m, nil
		}
		_, err := m.client.Send(daemon.Request{
			Action:  "add_task",
			Project: prj,
			Title:   title,
			Module:  strings.TrimSpace(m.inputs[1].Value()),
			Desc:    strings.TrimSpace(m.inputs[2].Value()),
			Driver:  strings.TrimSpace(m.inputs[3].Value()),
		})
		if err != nil {
			m.statusMsg = "Add task failed: " + err.Error()
		} else {
			m.statusMsg = "Added task to " + prj
		}
		for i := range m.inputs {
			m.inputs[i].SetValue("")
		}
		m.modal = modalNone
		return m, nil
	}
	var cmd tea.Cmd
	m.inputs[m.inputFocus], cmd = m.inputs[m.inputFocus].Update(msg)
	return m, cmd
}

func (m Model) handleMainKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "q", "esc", "ctrl+c":
		m.modal = modalExit
	case "D":
		m.ExitChoice = ExitDetachOnly
		if m.closeFn != nil {
			m.closeFn()
		}
		return m, tea.Quit
	case "r":
		_, _ = m.client.Send(daemon.Request{Action: "resume"})
		m.statusMsg = "Queue running"
	case "p":
		_, _ = m.client.Send(daemon.Request{Action: "pause"})
		m.statusMsg = "Queue paused"
	case "a":
		if m.currentProjectName() != "" {
			m.modal = modalAddTask
			m.inputFocus = 0
			for i := range m.inputs {
				m.inputs[i].Blur()
			}
			m.inputs[0].Focus()
		}
	case "u":
		if prj, t := m.currentSelection(); prj != nil && t != nil && t.Status == store.StatusBlocked {
			_, _ = m.client.Send(daemon.Request{Action: "unblock_task", Project: prj.Entry.Name, TaskID: t.ID})
			m.statusMsg = "Reopened " + t.ID
		}
	case "e":
		if prj := m.currentProject(); prj != nil {
			_, _ = m.client.Send(daemon.Request{Action: "toggle_project", Project: prj.Entry.Name, Enabled: !prj.Entry.Enabled})
		}
	case "enter":
		if prj, t := m.currentSelection(); prj != nil && t != nil {
			_, _ = m.client.Send(daemon.Request{Action: "run_task", Project: prj.Entry.Name, TaskID: t.ID})
			m.statusMsg = "Triggered " + t.ID
		}
	case "j", "down":
		if prj := m.currentProject(); prj != nil && m.selectedTsk < len(prj.Tasks)-1 {
			m.selectedTsk++
			m.syncViewportContent()
		}
	case "k", "up":
		if m.selectedTsk > 0 {
			m.selectedTsk--
			m.syncViewportContent()
		}
	case "[", "left":
		if len(m.snap.Projects) > 0 {
			m.selectedPrj = (m.selectedPrj - 1 + len(m.snap.Projects)) % len(m.snap.Projects)
			m.selectedTsk = 0
			m.syncViewportContent()
		}
	case "]", "right", "tab":
		if len(m.snap.Projects) > 0 {
			m.selectedPrj = (m.selectedPrj + 1) % len(m.snap.Projects)
			m.selectedTsk = 0
			m.syncViewportContent()
		}
	case "1":
		m.activeTab = 0
		m.syncViewportContent()
	case "2":
		m.activeTab = 1
		m.syncViewportContent()
	case "3":
		m.activeTab = 2
		m.syncViewportContent()
	case "4":
		m.activeTab = 3
		m.syncViewportContent()
	case "pgup", "K":
		m.viewport.ScrollUp(5)
	case "pgdown", "J":
		m.viewport.ScrollDown(5)
	}
	return m, nil
}

func (m *Model) clampSelections() {
	if len(m.snap.Projects) == 0 {
		m.selectedPrj = 0
		m.selectedTsk = 0
		return
	}
	if m.selectedPrj >= len(m.snap.Projects) {
		m.selectedPrj = len(m.snap.Projects) - 1
	}
	tasks := m.snap.Projects[m.selectedPrj].Tasks
	if len(tasks) == 0 {
		m.selectedTsk = 0
	} else if m.selectedTsk >= len(tasks) {
		m.selectedTsk = len(tasks) - 1
	}
}

func (m Model) currentProject() *daemon.ProjectSnapshot {
	if len(m.snap.Projects) == 0 || m.selectedPrj >= len(m.snap.Projects) {
		return nil
	}
	return &m.snap.Projects[m.selectedPrj]
}

func (m Model) currentProjectName() string {
	if p := m.currentProject(); p != nil {
		return p.Entry.Name
	}
	return ""
}

func (m Model) currentSelection() (*daemon.ProjectSnapshot, *store.Task) {
	p := m.currentProject()
	if p == nil || len(p.Tasks) == 0 || m.selectedTsk >= len(p.Tasks) {
		return p, nil
	}
	return p, &p.Tasks[m.selectedTsk]
}

func (m *Model) resizeViewport() {
	w := m.width
	if w <= 0 {
		w = 100
	}
	h := m.height
	if h <= 0 {
		h = 30
	}
	rightW := w - (w * 38 / 100) - 6
	if rightW < 30 {
		rightW = 30
	}
	vpH := h - 13
	if vpH < 8 {
		vpH = 8
	}
	m.viewport.Width = rightW
	m.viewport.Height = vpH
}

func (m *Model) syncViewportContent() {
	prj, tsk := m.currentSelection()

	switch m.activeTab {
	case 0: // Live stream
		if len(m.events) == 0 {
			m.viewport.SetContent(mutedStyle.Render("No events yet. Press [r] to start queue or [Enter] to run selected task."))
			return
		}
		var b strings.Builder
		for _, ev := range m.events {
			ts := ev.Time.Local().Format("15:04:05")
			prefix := fmt.Sprintf("[%s]", ts)
			if ev.Project != "" {
				prefix += fmt.Sprintf(" %s", ev.Project)
			}
			if ev.TaskID != "" {
				prefix += fmt.Sprintf("/%s", ev.TaskID)
			}
			if ev.Stage != "" {
				prefix += fmt.Sprintf(" (%s)", ev.Stage)
			}
			line := fmt.Sprintf("%s %s", mutedStyle.Render(prefix), ev.Message)
			b.WriteString(line + "\n")
		}
		m.viewport.SetContent(b.String())

	case 1: // Contract
		if prj == nil || tsk == nil {
			m.viewport.SetContent(mutedStyle.Render("Select a task to view its locked contract."))
			return
		}
		cPath := filepath.Join(prj.Entry.Path, config.RepoDirName, config.ContractsDirName, tsk.ID+".md")
		data, err := os.ReadFile(cPath)
		if err != nil {
			m.viewport.SetContent(mutedStyle.Render(fmt.Sprintf("No locked contract yet at %s.\nStage 0 will generate it before Red tests run.", cPath)))
			return
		}
		m.viewport.SetContent(string(data))

	case 2: // Diff
		if prj == nil || tsk == nil {
			m.viewport.SetContent(mutedStyle.Render("Select a task to view its git diff."))
			return
		}
		dPath := filepath.Join(config.RunsDir(prj.Entry.Path), tsk.ID, "03-diff.patch")
		data, err := os.ReadFile(dPath)
		if err != nil {
			m.viewport.SetContent(mutedStyle.Render("No diff recorded yet for " + tsk.ID))
			return
		}
		m.viewport.SetContent(string(data))

	case 3: // Runs & Gates
		if prj == nil {
			m.viewport.SetContent(mutedStyle.Render("No project selected."))
			return
		}
		var b strings.Builder
		if prj.Config != nil {
			b.WriteString(titleStyle.Render("Gates & Drivers ("+prj.Config.Project.Stack+")") + "\n")
			fmt.Fprintf(&b, "  Typecheck : %s\n", emptyDash(prj.Config.Gates.TypecheckCmd))
			fmt.Fprintf(&b, "  Test      : %s\n", emptyDash(prj.Config.Gates.TestCmd))
			fmt.Fprintf(&b, "  Check     : %s\n", emptyDash(prj.Config.Gates.CheckCmd))
			fmt.Fprintf(&b, "  Build     : %s\n", emptyDash(prj.Config.Gates.BuildCmd))
			fmt.Fprintf(&b, "  Contract  : %s (%s)\n", prj.Config.Stages.Contract.Driver, prj.Config.Stages.Contract.Model)
			fmt.Fprintf(&b, "  Red       : %s (%s)\n", prj.Config.Stages.Red.Driver, prj.Config.Stages.Red.Model)
			fmt.Fprintf(&b, "  Green     : %s (%s)\n", prj.Config.Stages.Green.Driver, prj.Config.Stages.Green.Model)
			fmt.Fprintf(&b, "  Audit     : %s (%s)\n", prj.Config.Stages.Audit.Driver, prj.Config.Stages.Audit.Model)
			fmt.Fprintf(&b, "  Commit    : %s (%s)\n\n", prj.Config.Stages.Commit.Driver, prj.Config.Stages.Commit.Model)
		}
		b.WriteString(titleStyle.Render("Recent Stage Runs") + "\n")
		if len(prj.RecentRuns) == 0 {
			b.WriteString("  (none yet)\n")
		}
		for _, r := range prj.RecentRuns {
			if tsk != nil && r.TaskID != tsk.ID {
				continue
			}
			fmt.Fprintf(&b, "  %s %-8s %-6s %-16s %6dms  %s\n",
				r.TaskID, r.Stage, r.Driver, r.Model, r.DurationMs, r.Outcome)
		}
		m.viewport.SetContent(b.String())
	}
}

func (m Model) View() string {
	w := m.width
	if w <= 0 {
		w = 100
	}

	header := m.renderHeader(w)
	stepper := m.renderSerialStepper(w)

	leftW := w * 38 / 100
	if leftW < 34 {
		leftW = 34
	}
	rightW := w - leftW - 4
	if rightW < 32 {
		rightW = 32
	}
	bodyH := m.height - 11
	if bodyH < 10 {
		bodyH = 10
	}

	leftPane := activePanelStyle.Width(leftW).Height(bodyH).Render(m.renderLeftPane(leftW - 2))
	rightPane := panelStyle.Width(rightW).Height(bodyH).Render(m.renderRightPane())
	body := lipgloss.JoinHorizontal(lipgloss.Top, leftPane, rightPane)

	footerText := "[r] Run/Resume  [p] Pause  [a] Add Task  [Enter] Run Selected  [u] Unblock  [1-4] Tabs  [D] Detach UI  [q] Detach/Stop"
	if m.statusMsg != "" {
		footerText = m.statusMsg + "   •   " + footerText
	}
	footer := footerStyle.Width(w).Render(footerText)

	view := lipgloss.JoinVertical(lipgloss.Left, header, stepper, body, footer)

	if m.modal == modalExit {
		return m.renderOverlay(view, m.renderExitModal(), w, m.height)
	}
	if m.modal == modalAddTask {
		return m.renderOverlay(view, m.renderAddTaskModal(), w, m.height)
	}
	return view
}

func (m Model) renderHeader(w int) string {
	var stateBadge string
	switch m.snap.State {
	case daemon.StateRunning:
		stateBadge = badgeRunning.Render("RUNNING")
	case daemon.StatePaused:
		stateBadge = badgePaused.Render("PAUSED")
	case daemon.StateStopping:
		stateBadge = badgeStopped.Render("STOPPING")
	default:
		stateBadge = badgePaused.Render("IDLE")
	}

	lockBadge := mutedStyle.Render("Ollama: idle")
	if m.snap.OllamaLocked {
		holder := "locked"
		if m.snap.OllamaHolder != nil {
			holder = fmt.Sprintf("%s (%s/%s)", m.snap.OllamaHolder.Model, m.snap.OllamaHolder.Project, m.snap.OllamaHolder.TaskID)
		}
		lockBadge = badgeLock.Render("OLLAMA LOCK: " + holder)
	}

	active := "No active task"
	if m.snap.ActiveTaskID != "" {
		elapsed := ""
		if !m.snap.StageStarted.IsZero() {
			elapsed = " " + time.Since(m.snap.StageStarted).Round(time.Second).String()
		}
		active = fmt.Sprintf("%s %s/%s • %s (%s %s)%s",
			m.spinner.View(), m.snap.ActiveProject, m.snap.ActiveTaskID,
			m.snap.ActiveStage, m.snap.ActiveDriver, m.snap.ActiveModel, elapsed)
	}

	left := fmt.Sprintf("ANVAY (PID %d)  %s  %s", m.snap.PID, stateBadge, lockBadge)
	gap := w - lipgloss.Width(left) - lipgloss.Width(active) - 2
	if gap < 2 {
		gap = 2
	}
	return headerStyle.Width(w).Render(left + strings.Repeat(" ", gap) + active)
}

func (m Model) renderSerialStepper(w int) string {
	_, selectedTask := m.currentSelection()
	activeStage := m.snap.ActiveStage
	activeIdx := -1
	isBlocked := false

	if m.snap.ActiveTaskID != "" {
		for i, st := range serialStages {
			if st.key == activeStage {
				activeIdx = i
				break
			}
		}
	} else if selectedTask != nil {
		if selectedTask.Status == store.StatusDone {
			activeIdx = len(serialStages)
		} else if selectedTask.Status == store.StatusBlocked {
			isBlocked = true
			for i, st := range serialStages {
				if st.key == selectedTask.CurrentStage {
					activeIdx = i
					break
				}
			}
		}
	}

	boxes := make([]string, 0, len(serialStages)*2)
	for i, st := range serialStages {
		var box string
		switch {
		case isBlocked && i == activeIdx:
			box = stageBlockedStyle.Render("✗ " + st.label)
		case activeIdx == len(serialStages) || (activeIdx > i && m.snap.ActiveTaskID != ""):
			box = stageDoneStyle.Render("✓ " + st.label)
		case i == activeIdx && m.snap.ActiveTaskID != "":
			box = stageActiveStyle.Render(m.spinner.View() + " " + st.label)
		default:
			box = stagePendingStyle.Render("○ " + st.label)
		}
		boxes = append(boxes, box)
		if i < len(serialStages)-1 {
			boxes = append(boxes, mutedStyle.Render(" ─▶ "))
		}
	}
	return lipgloss.NewStyle().Width(w).Padding(0, 1).Render(lipgloss.JoinHorizontal(lipgloss.Center, boxes...))
}

func (m Model) renderLeftPane(innerW int) string {
	var b strings.Builder
	b.WriteString(titleStyle.Render("Projects") + " " + mutedStyle.Render("([/] switch, [e] toggle)") + "\n")
	if len(m.snap.Projects) == 0 {
		b.WriteString(mutedStyle.Render("  No projects registered. Run `anvay init` in a repo.") + "\n")
	} else {
		for i, p := range m.snap.Projects {
			openCnt, doneCnt, blkCnt := 0, 0, 0
			for _, t := range p.Tasks {
				switch t.Status {
				case store.StatusDone:
					doneCnt++
				case store.StatusBlocked:
					blkCnt++
				default:
					openCnt++
				}
			}
			en := "ON "
			if !p.Entry.Enabled {
				en = "OFF"
			}
			line := fmt.Sprintf(" %s [%s] %s (%d open, %d done, %d blk)",
				marker(i == m.selectedPrj), en, p.Entry.Name, openCnt, doneCnt, blkCnt)
			if i == m.selectedPrj {
				b.WriteString(selectedRowStyle.Width(innerW).Render(line) + "\n")
			} else {
				b.WriteString(textStyle.Render(line) + "\n")
			}
		}
	}

	b.WriteString("\n" + titleStyle.Render("Serial Task Order") + " " + mutedStyle.Render("(↑/↓, Enter=run)") + "\n")
	prj := m.currentProject()
	if prj == nil || len(prj.Tasks) == 0 {
		b.WriteString(mutedStyle.Render("  No tasks queued. Press [a] to add a task.") + "\n")
		return b.String()
	}

	for i, t := range prj.Tasks {
		icon := "○"
		switch t.Status {
		case store.StatusInProgress:
			icon = "●"
		case store.StatusDone:
			icon = "✓"
		case store.StatusBlocked:
			icon = "✗"
		}
		extra := ""
		if len(t.DependsOn) > 0 {
			extra = " ←" + strings.Join(t.DependsOn, ",")
		}
		if t.CommitSHA != "" {
			extra += " @" + t.CommitSHA
		}
		row := fmt.Sprintf(" %s %s %-5s %s%s", marker(i == m.selectedTsk), icon, t.ID, t.Title, extra)
		if len(row) > innerW {
			row = row[:innerW-1] + "…"
		}
		if i == m.selectedTsk {
			b.WriteString(selectedRowStyle.Width(innerW).Render(row) + "\n")
		} else {
			b.WriteString(textStyle.Render(row) + "\n")
		}
	}
	return b.String()
}

func (m Model) renderRightPane() string {
	tabs := []string{"1 Live", "2 Contract", "3 Diff", "4 Runs & Gates"}
	renderedTabs := make([]string, 0, len(tabs))
	for i, label := range tabs {
		if i == m.activeTab {
			renderedTabs = append(renderedTabs, tabActiveStyle.Render(label))
		} else {
			renderedTabs = append(renderedTabs, tabInactiveStyle.Render(label))
		}
	}
	tabBar := lipgloss.JoinHorizontal(lipgloss.Left, renderedTabs...)
	return lipgloss.JoinVertical(lipgloss.Left, tabBar, "", m.viewport.View())
}

func (m Model) renderExitModal() string {
	body := strings.Join([]string{
		titleStyle.Render("Exit Anvay TUI"),
		"",
		"Choose how to exit:",
		"  [d] Detach UI only        (keep background daemon running 24x7)",
		"  [s] Stop entire process   (shut down daemon + cancel active step)",
		"  [c] Cancel                (return to TUI)",
	}, "\n")
	return modalStyle.Render(body)
}

func (m Model) renderAddTaskModal() string {
	var b strings.Builder
	b.WriteString(titleStyle.Render("Add Task to "+m.currentProjectName()) + "\n\n")
	labels := []string{"Title", "Module", "Spec", "Driver"}
	for i, in := range m.inputs {
		fmt.Fprintf(&b, "%-7s %s\n", labels[i]+":", in.View())
	}
	b.WriteString("\n" + mutedStyle.Render("Tab/Enter=Next field & Submit  •  Esc=Cancel"))
	return modalStyle.Width(64).Render(b.String())
}

func (m Model) renderOverlay(base, overlay string, w, h int) string {
	if w <= 0 {
		w = 100
	}
	if h <= 0 {
		h = 30
	}
	return lipgloss.Place(w, h, lipgloss.Center, lipgloss.Center, overlay, lipgloss.WithWhitespaceChars(" "), lipgloss.WithWhitespaceForeground(lipgloss.Color("236")))
}

func marker(selected bool) string {
	if selected {
		return "▸"
	}
	return " "
}

func emptyDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "—"
	}
	return s
}
