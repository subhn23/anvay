package tui

import "github.com/charmbracelet/lipgloss"

var (
	colorBgPanel   = lipgloss.Color("235")
	colorBorder    = lipgloss.Color("240")
	colorAccent    = lipgloss.Color("75")
	colorGreen     = lipgloss.Color("78")
	colorAmber     = lipgloss.Color("214")
	colorRed       = lipgloss.Color("203")
	colorMuted     = lipgloss.Color("244")
	colorText      = lipgloss.Color("252")
	colorHighlight = lipgloss.Color("238")

	headerStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("255")).
			Background(lipgloss.Color("236")).
			Padding(0, 1)

	panelStyle = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(colorBorder).
			Padding(0, 1)

	activePanelStyle = lipgloss.NewStyle().
				Border(lipgloss.RoundedBorder()).
				BorderForeground(colorAccent).
				Padding(0, 1)

	titleStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(colorAccent)

	mutedStyle = lipgloss.NewStyle().Foreground(colorMuted)
	textStyle  = lipgloss.NewStyle().Foreground(colorText)

	badgeRunning = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("16")).Background(colorGreen).Padding(0, 1)
	badgePaused  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("16")).Background(colorAmber).Padding(0, 1)
	badgeStopped = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("255")).Background(colorRed).Padding(0, 1)
	badgeLock    = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("16")).Background(lipgloss.Color("117")).Padding(0, 1)

	stageDoneStyle    = lipgloss.NewStyle().Bold(true).Foreground(colorGreen).Border(lipgloss.NormalBorder()).BorderForeground(colorGreen).Padding(0, 1)
	stageActiveStyle  = lipgloss.NewStyle().Bold(true).Foreground(colorAmber).Border(lipgloss.DoubleBorder()).BorderForeground(colorAmber).Padding(0, 1)
	stagePendingStyle = lipgloss.NewStyle().Foreground(colorMuted).Border(lipgloss.NormalBorder()).BorderForeground(colorBorder).Padding(0, 1)
	stageBlockedStyle = lipgloss.NewStyle().Bold(true).Foreground(colorRed).Border(lipgloss.NormalBorder()).BorderForeground(colorRed).Padding(0, 1)

	selectedRowStyle = lipgloss.NewStyle().
				Background(colorHighlight).
				Foreground(lipgloss.Color("255")).
				Bold(true)

	tabActiveStyle = lipgloss.NewStyle().
			Bold(true).
			Foreground(lipgloss.Color("16")).
			Background(colorAccent).
			Padding(0, 1)

	tabInactiveStyle = lipgloss.NewStyle().
				Foreground(colorMuted).
				Background(colorBgPanel).
				Padding(0, 1)

	modalStyle = lipgloss.NewStyle().
			Border(lipgloss.DoubleBorder()).
			BorderForeground(colorAccent).
			Background(lipgloss.Color("234")).
			Padding(1, 2)

	footerStyle = lipgloss.NewStyle().
			Foreground(colorMuted).
			Padding(0, 1)
)
