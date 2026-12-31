package dev

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// RunTUIOrStatus is the `dzb local` bare entry: TUI on a terminal, plain
// status otherwise.
func RunTUIOrStatus(mode string, out io.Writer) error {
	stack, err := NewStack(nil, false, out)
	if err != nil {
		return err
	}
	if !stdoutIsTerminal() {
		stack.PrintStatus(stack.Status())
		return nil
	}
	_, tuiErr := tea.NewProgram(newTUI(stack, mode), tea.WithAltScreen()).Run()
	return tuiErr
}

func stdoutIsTerminal() bool {
	info, err := os.Stdout.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}

type tuiRow struct {
	kind    string // "infra" | "svc"
	name    string // canonical key
	display string
	port    int
}

type tickMsg time.Time
type statusMsg struct{ st Status }
type logMsg struct{ text string }
type actionMsg struct {
	note string
	err  error
}

type tuiModel struct {
	stack    *Stack
	mode     string
	rows     []tuiRow
	selected int
	status   Status
	logs     string
	err      string
	busy     string
	width    int
	height   int
}

func newTUI(stack *Stack, mode string) tuiModel {
	env := LoadEnv(stack.Paths.Deploy + string(os.PathSeparator) + ".env")
	rows := []tuiRow{
		{kind: "infra", name: "postgres", display: "postgres", port: env.PGPort()},
		{kind: "infra", name: "redis", display: "redis", port: env.RedisPort()},
	}
	for _, svc := range ServiceTargets {
		rows = append(rows, tuiRow{kind: "svc", name: svc, display: svc, port: ServicePort(svc, env)})
	}
	return tuiModel{stack: stack, mode: mode, rows: rows}
}

func (m tuiModel) Init() tea.Cmd {
	return tea.Batch(pollStatus(m.stack), pollLogs(m))
}

func pollStatus(stack *Stack) tea.Cmd {
	return func() tea.Msg {
		return statusMsg{st: stack.Status()}
	}
}

func pollLogs(m tuiModel) tea.Cmd {
	return func() tea.Msg {
		row := m.rows[m.selected]
		var text string
		if row.kind == "infra" {
			text, _ = m.stack.InfraDriver().ContainerLogsText(row.name, 200)
			if text == "" {
				text = "(no container logs yet)"
			}
		} else {
			data, err := os.ReadFile(m.stack.logFile(row.name))
			if err != nil {
				text = "(no log yet: " + m.stack.logFile(row.name) + ")"
			} else {
				lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
				if len(lines) > 40 {
					lines = lines[len(lines)-40:]
				}
				text = strings.Join(lines, "\n")
			}
		}
		return logMsg{text}
	}
}

func actionCmd(m *tuiModel, note string, fn func() error) tea.Cmd {
	m.busy = note
	return func() tea.Msg {
		err := fn()
		return actionMsg{note: note, err: err}
	}
}

func (m tuiModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		return m, nil
	case tea.KeyMsg:
		switch msg.String() {
		case "q", "ctrl+c", "esc":
			return m, tea.Quit
		case "up", "k":
			if m.selected > 0 {
				m.selected--
			}
			return m, pollLogs(m)
		case "down", "j":
			if m.selected < len(m.rows)-1 {
				m.selected++
			}
			return m, pollLogs(m)
		case "s":
			row := m.rows[m.selected]
			return m, actionCmd(&m, "starting "+row.name, func() error { return m.start(row) })
		case "x":
			row := m.rows[m.selected]
			return m, actionCmd(&m, "stopping "+row.name, func() error { return m.stop(row) })
		case "r":
			row := m.rows[m.selected]
			return m, actionCmd(&m, "restarting "+row.name, func() error {
				if err := m.stop(row); err != nil {
					return err
				}
				return m.start(row)
			})
		case "o":
			return m, actionCmd(&m, "opening browser", func() error { return m.stack.Open() })
		case "enter", "l":
			return m, pollLogs(m)
		}
		return m, nil
	case tickMsg:
		return m, tea.Batch(pollStatus(m.stack), pollLogs(m))
	case statusMsg:
		m.status = msg.st
		return m, tea.Tick(2*time.Second, func(time.Time) tea.Msg { return tickMsg{} })
	case logMsg:
		m.logs = msg.text
		return m, nil
	case actionMsg:
		m.busy = ""
		if msg.err != nil {
			m.err = fmt.Sprintf("%s failed: %v", msg.note, msg.err)
		} else {
			m.err = ""
		}
		return m, tea.Batch(pollStatus(m.stack), pollLogs(m))
	}
	return m, nil
}

func (m *tuiModel) start(row tuiRow) error {
	if row.kind == "infra" {
		return m.stack.InfraDriver().Up()
	}
	env := LoadEnv(m.stack.Paths.Deploy + string(os.PathSeparator) + ".env")
	return m.stack.StartService(row.name, env)
}

func (m *tuiModel) stop(row tuiRow) error {
	if row.kind == "infra" {
		return m.stack.InfraDriver().Down()
	}
	m.stack.StopTarget(row.name)
	return nil
}

var (
	titleStyle = lipgloss.NewStyle().Bold(true)
	selStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("39"))
	runStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("35"))
	stopStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("241"))
	errStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("196"))
	logStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("250"))
	helpStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("241"))
)

func (m tuiModel) View() string {
	var b strings.Builder
	b.WriteString(titleStyle.Render("dzb " + m.mode))
	plugins := strings.Join(m.status.Plugins, ",")
	if plugins == "" {
		plugins = strings.Join(m.Plugins(), ",")
	}
	b.WriteString("  plugins: " + plugins)
	if m.busy != "" {
		b.WriteString("  … " + m.busy)
	}
	b.WriteString("\n")
	b.WriteString(helpStyle.Render("↑↓ select · s start · x stop · r restart · o open · enter refresh · q quit") + "\n\n")

	for i, row := range m.rows {
		running, pid := m.rowState(row)
		state := stopStyle.Render("stopped")
		if running {
			state = runStyle.Render(fmt.Sprintf("running(pid %d)", pid))
		}
		marker := "  "
		style := lipgloss.NewStyle()
		if i == m.selected {
			marker = "> "
			style = selStyle
		}
		b.WriteString(style.Render(fmt.Sprintf("%s%-12s %-18s :%d", marker, row.display, state, row.port)) + "\n")
	}
	if m.err != "" {
		b.WriteString("\n" + errStyle.Render(m.err) + "\n")
	}

	logLines := strings.Split(m.logs, "\n")
	maxLog := 14
	if m.height > 20 {
		maxLog = m.height - 8
	}
	if len(logLines) > maxLog {
		logLines = logLines[len(logLines)-maxLog:]
	}
	b.WriteString("\n" + titleStyle.Render("logs ("+m.rows[m.selected].name+")") + "\n")
	for _, line := range logLines {
		if len(line) > 160 {
			line = line[:157] + "..."
		}
		b.WriteString(logStyle.Render(line) + "\n")
	}
	return b.String()
}

func (m tuiModel) rowState(row tuiRow) (bool, int) {
	if row.kind == "infra" {
		if row.name == "postgres" {
			return m.status.Postgres.Running, 0
		}
		return m.status.Redis.Running, 0
	}
	for _, svc := range m.status.Services {
		if svc.Name == row.name {
			return svc.Running, svc.PID
		}
	}
	return false, 0
}

// Plugins returns the current selection for display fallback.
func (m tuiModel) Plugins() []string { return m.stack.Plugins }
