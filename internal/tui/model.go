package tui

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/olliecrow/slurm_monitor/internal/monitor"
	"github.com/olliecrow/slurm_monitor/internal/slurm"
	"github.com/olliecrow/slurm_monitor/internal/transport"
)

type Options struct {
	Source        string
	FilterSummary string
	Compact       bool
	NoColor       bool
	Refresh       time.Duration
	RefreshCh     chan<- struct{}
	Updates       <-chan monitor.Update
}

type Model struct {
	source        string
	filterSummary string
	compact       bool
	refresh       time.Duration
	refreshCh     chan<- struct{}
	updates       <-chan monitor.Update

	width  int
	height int

	now time.Time

	state               monitor.State
	lastError           string
	lastSuccess         time.Time
	nextRetry           time.Time
	consecutiveFailures int
	pulseIndex          int

	paused          bool
	showHelp        bool
	snapshot        *slurm.Snapshot
	pendingSnapshot *slurm.Snapshot
	snapshotSorted  bool

	styles styles
}

type styles struct {
	title      lipgloss.Style
	dim        lipgloss.Style
	heading    lipgloss.Style
	section    lipgloss.Style
	total      lipgloss.Style
	value      lipgloss.Style
	statusOK   lipgloss.Style
	statusWarn lipgloss.Style
	statusBad  lipgloss.Style
	errorLabel lipgloss.Style
}

type updateMsg struct {
	update monitor.Update
}

type tickMsg struct {
	now time.Time
}

type channelClosedMsg struct{}

var pulseFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

const (
	frameRightGutter                 = 1
	dashboardHorizontalPadding       = 1
	dashboardFrameHorizontalOverhead = 2 + 2*dashboardHorizontalPadding
	aggregateNameMinWidth            = 16
	aggregateNameMaxWidth            = 24
	aggregateNameGap                 = 2
	aggregateColumnGap               = 1
	aggregateGroupGap                = 3
	widePartitionMinimumLines        = 5
	pendingReasonTaskWidth           = 14
	pendingReasonResourceWidth       = 14
	pendingReasonColumnGaps          = 3
	viewportClipText                 = "... output clipped to terminal height ..."
)

func NewModel(opts Options) Model {
	return Model{
		source:        opts.Source,
		filterSummary: transport.CleanText(opts.FilterSummary),
		compact:       opts.Compact,
		refresh:       opts.Refresh,
		refreshCh:     opts.RefreshCh,
		updates:       opts.Updates,
		now:           time.Now(),
		state:         monitor.StateReconnecting,
		styles:        defaultStyles(opts.NoColor),
	}
}

func defaultStyles(noColor bool) styles {
	if noColor {
		return styles{
			title:      lipgloss.NewStyle().Bold(true),
			dim:        lipgloss.NewStyle(),
			heading:    lipgloss.NewStyle(),
			section:    lipgloss.NewStyle().Bold(true),
			total:      lipgloss.NewStyle().Bold(true),
			value:      lipgloss.NewStyle(),
			statusOK:   lipgloss.NewStyle().Bold(true),
			statusWarn: lipgloss.NewStyle().Bold(true),
			statusBad:  lipgloss.NewStyle().Bold(true),
			errorLabel: lipgloss.NewStyle().Bold(true),
		}
	}

	return styles{
		title:      lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("39")),
		dim:        lipgloss.NewStyle().Foreground(lipgloss.Color("245")),
		heading:    lipgloss.NewStyle().Foreground(lipgloss.Color("245")),
		section:    lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("75")),
		total:      lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("255")),
		value:      lipgloss.NewStyle().Foreground(lipgloss.Color("252")),
		statusOK:   lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("42")),
		statusWarn: lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("220")),
		statusBad:  lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("203")),
		errorLabel: lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("203")),
	}
}

func (m Model) Init() tea.Cmd {
	return tea.Batch(waitForUpdate(m.updates), tickCmd())
}

func waitForUpdate(ch <-chan monitor.Update) tea.Cmd {
	return func() tea.Msg {
		update, ok := <-ch
		if !ok {
			return channelClosedMsg{}
		}
		return updateMsg{update: update}
	}
}

func tickCmd() tea.Cmd {
	return tea.Tick(1*time.Second, func(t time.Time) tea.Msg {
		return tickMsg{now: t}
	})
}

func prepareSortedSnapshot(src *slurm.Snapshot) *slurm.Snapshot {
	if src == nil {
		return nil
	}
	snap := *src
	snap.Partitions = append([]slurm.PartitionSummary(nil), src.Partitions...)
	slurm.SortPartitionsForDisplay(snap.Partitions)
	snap.Users = append([]slurm.UserSummary(nil), src.Users...)
	slurm.SortUsersForDisplay(snap.Users)
	snap.PendingReasons = append([]slurm.PendingReasonSummary(nil), src.PendingReasons...)
	slurm.SortPendingReasonsForDisplay(snap.PendingReasons)
	return &snap
}

func (m *Model) triggerRefresh() {
	if m.refreshCh == nil {
		return
	}
	select {
	case m.refreshCh <- struct{}{}:
	default:
	}
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyMsg:
		switch msg.String() {
		case "ctrl+c", "q":
			return m, tea.Quit
		case "?":
			m.showHelp = !m.showHelp
		case "esc":
			if m.showHelp {
				m.showHelp = false
			}
		case "r":
			if !m.showHelp {
				m.triggerRefresh()
			}
		case "p", " ":
			if !m.showHelp {
				m.paused = !m.paused
				if !m.paused && m.pendingSnapshot != nil {
					m.snapshot = m.pendingSnapshot
					m.pendingSnapshot = nil
					m.snapshotSorted = true
				}
			}
		case "c":
			if !m.showHelp {
				m.compact = !m.compact
			}
		}
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
	case updateMsg:
		m.state = msg.update.State
		m.lastError = msg.update.LastError
		m.lastSuccess = msg.update.LastSuccess
		m.nextRetry = msg.update.NextRetry
		m.consecutiveFailures = msg.update.ConsecutiveFailures
		if msg.update.Snapshot != nil {
			sorted := prepareSortedSnapshot(msg.update.Snapshot)
			m.lastError = ""
			if m.paused {
				m.pendingSnapshot = sorted
			} else {
				m.snapshot = sorted
				m.pendingSnapshot = nil
				m.snapshotSorted = true
			}
		}
		return m, waitForUpdate(m.updates)
	case tickMsg:
		m.now = msg.now
		m.pulseIndex = (m.pulseIndex + 1) % len(pulseFrames)
		return m, tickCmd()
	case channelClosedMsg:
		return m, tea.Quit
	}
	return m, nil
}

func (m Model) View() string {
	viewWidth := stabilizedFrameWidth(m.width)
	if viewWidth <= 0 || m.height <= 0 {
		return "initializing..."
	}
	m.width = viewWidth

	now := m.now
	if now.IsZero() {
		now = time.Now()
	}

	header := m.renderHeader(now)
	footer := m.renderFooter(viewWidth)
	headerLines := lineCount(header)
	footerLines := lineCount(footer)
	bodyHeight := max(m.height-headerLines-footerLines, 1)

	body := m.renderDashboard(bodyHeight)
	top := lipgloss.JoinVertical(lipgloss.Left, header, body)
	joined := pinFooterToBottom(top, footer, m.height)
	return clipToViewport(joined, viewWidth, m.height)
}

func (m Model) isStale(now time.Time) bool {
	if m.lastSuccess.IsZero() {
		return false
	}
	if m.state != monitor.StateConnected {
		return true
	}
	if m.refresh > 0 && now.Sub(m.lastSuccess) > 2*m.refresh {
		return true
	}
	return false
}

func (m Model) renderHeader(now time.Time) string {
	statusText, statusChip := m.renderStatusText(now)
	pulse := pulseFrames[m.pulseIndex%len(pulseFrames)]
	statusText = pulse + " " + statusText
	ageText := "updated never"
	if !m.lastSuccess.IsZero() {
		ageText = "updated " + humanDuration(now.Sub(m.lastSuccess)) + " ago"
		if m.isStale(now) {
			ageText += " (stale)"
		}
	}

	title := m.styles.title.Render("SLURM MONITOR")
	source := m.styles.value.Render(transport.CleanText(m.source))
	filter := ""
	if m.filterSummary != "" {
		filter = m.styles.dim.Render("[" + m.filterSummary + "]")
	}
	clock := m.styles.dim.Render(now.Format("15:04:05"))
	age := m.styles.dim.Render(ageText)
	right := statusChip.Render(statusText)
	left := title
	var candidates []string
	if filter != "" {
		candidates = []string{
			title + "  " + source + "  " + filter + "  " + age + "  " + clock,
			title + "  " + filter + "  " + age + "  " + clock,
			title + "  " + filter + "  " + age,
			title + "  " + filter,
			title + "  " + source + "  " + age + "  " + clock,
			title + "  " + age + "  " + clock,
			title + "  " + age,
			title,
		}
	} else {
		candidates = []string{
			title + "  " + source + "  " + age + "  " + clock,
			title + "  " + age + "  " + clock,
			title + "  " + age,
			title,
		}
	}
	for _, candidate := range candidates {
		if lipgloss.Width(candidate)+1+lipgloss.Width(right) <= m.width {
			left = candidate
			break
		}
	}
	line1 := joinWithPaddingKeepRight(left, right, m.width)
	if m.lastError == "" {
		return line1
	}
	line2 := truncateRunes(m.styles.errorLabel.Render("error: "+transport.LastErrorLine(m.lastError)), m.width)
	return line1 + "\n" + line2
}

func (m Model) renderStatusText(now time.Time) (string, lipgloss.Style) {
	if m.paused && m.snapshot != nil {
		if m.state == monitor.StateConnected {
			return "paused", m.styles.statusWarn
		}
	}
	if m.snapshot == nil && strings.TrimSpace(m.lastError) == "" {
		return "loading", m.styles.statusWarn
	}

	failSuffix := ""
	if m.consecutiveFailures > 0 {
		failSuffix = fmt.Sprintf(" #%d", m.consecutiveFailures)
	}

	var text string
	var style lipgloss.Style
	switch m.state {
	case monitor.StateConnected:
		text = "connected"
		style = m.styles.statusOK
	case monitor.StateDisconnected:
		text = "disconnected" + failSuffix
		style = m.styles.statusBad
	case monitor.StateDisconnectedRecovering:
		next := ""
		if !m.nextRetry.IsZero() && m.nextRetry.After(now) {
			next = fmt.Sprintf(" (retry in %s)", humanDuration(m.nextRetry.Sub(now)))
		}
		text = "disconnected, recovering" + failSuffix + next
		style = m.styles.statusBad
	default:
		next := ""
		if !m.nextRetry.IsZero() && m.nextRetry.After(now) {
			next = fmt.Sprintf(" (retry in %s)", humanDuration(m.nextRetry.Sub(now)))
		}
		text = "reconnecting" + failSuffix + next
		style = m.styles.statusWarn
	}
	if m.paused {
		text += " (paused)"
		style = m.styles.statusWarn
	}
	return text, style
}

func (m Model) renderFooter(width int) string {
	var candidates []string
	switch {
	case m.showHelp:
		candidates = []string{
			"press ? or Esc to close help · q quit",
			"?/Esc close · q quit",
			"q to exit",
		}
	case m.state == monitor.StateDisconnected:
		candidates = []string{
			"permanent failure (not retrying) · q to exit",
			"permanent failure · q to exit",
			"q to exit",
		}
	default:
		pauseLabel := "p pause"
		if m.paused {
			pauseLabel = "p resume"
		}
		candidates = []string{
			"q quit · r refresh · " + pauseLabel + " · c compact · ? help",
			"q quit · r refresh · " + pauseLabel + " · ? help",
			"q quit · ? help",
			"q to exit",
		}
	}

	chosen := candidates[len(candidates)-1]
	for _, candidate := range candidates {
		if lipgloss.Width(candidate) <= width {
			chosen = candidate
			break
		}
	}
	if m.state == monitor.StateDisconnected && !m.showHelp {
		return m.styles.statusBad.Render(truncateRunes(chosen, width))
	}
	return m.styles.dim.Render(truncateRunes(chosen, width))
}

func (m Model) renderHelpOverlay(contentWidth, contentHeight int) string {
	if contentHeight <= 0 {
		return ""
	}
	lines := []string{
		m.sectionTitle("Controls · read-only"),
		"q / Ctrl+C   Quit and restore terminal",
		"r            Refresh now (trigger immediate poll)",
		"p / Space    Pause or resume display updates",
		"c            Toggle compact / expanded layout",
		"? / Esc      Toggle or close this help overlay",
		"",
		m.sectionTitle("Status & layout legend"),
		"connected / reconnecting #N / disconnected",
		"(stale)      Displayed snapshot is behind live updates",
		"X shown · N hidden  Section rows capped to fit height",
		"Read-only: slurm-monitor never mutates Slurm state.",
	}
	lines = clipLines(lines, contentHeight)
	lines = fitLinesToWidth(lines, contentWidth)
	return strings.Join(lines, "\n")
}

func (m Model) sectionTitle(label string) string {
	return m.styles.section.Render(label)
}
