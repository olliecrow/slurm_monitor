package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
)

func (m Model) renderDashboard(maxHeight int) string {
	contentWidth, contentHeight, framed := dashboardContentSize(m.width, maxHeight)
	var content string
	switch {
	case m.showHelp:
		content = m.renderHelpOverlay(contentWidth, contentHeight)
	case m.snapshot == nil:
		content = "Waiting for the first successful snapshot..."
	default:
		layout := aggregateGridLayoutForSnapshot(m.snapshot, contentWidth)
		expanded := !m.compact && layout.width() <= contentWidth
		content = m.renderDashboardSectionsWithBudgetAndLayout(contentHeight, expanded, contentWidth, layout)
	}
	content = clipToHeight(content, contentHeight)
	if framed {
		return m.frameDashboard(content, contentWidth)
	}
	return content
}

func dashboardContentSize(frameWidth, maxHeight int) (int, int, bool) {
	contentWidth := frameWidth - dashboardFrameHorizontalOverhead
	contentHeight := maxHeight - 2
	if contentWidth < 1 || contentHeight < 1 {
		return max(1, frameWidth), max(1, maxHeight), false
	}
	return contentWidth, contentHeight, true
}

func (m Model) frameDashboard(content string, contentWidth int) string {
	border := func(s string) string { return m.styles.dim.Render(s) }
	horizontalWidth := contentWidth + 2*dashboardHorizontalPadding
	lines := []string{border("╭" + strings.Repeat("─", horizontalWidth) + "╮")}
	for line := range strings.SplitSeq(content, "\n") {
		if line == "" {
			lines = append(lines, border("├"+strings.Repeat("─", horizontalWidth)+"┤"))
			continue
		}
		line = truncateRunes(line, contentWidth)
		line += strings.Repeat(" ", max(0, contentWidth-lipgloss.Width(line)))
		lines = append(lines,
			border("│")+
				strings.Repeat(" ", dashboardHorizontalPadding)+
				line+
				strings.Repeat(" ", dashboardHorizontalPadding)+
				border("│"),
		)
	}
	lines = append(lines, border("╰"+strings.Repeat("─", horizontalWidth)+"╯"))
	return strings.Join(lines, "\n")
}

func (m Model) renderDashboardSectionsWithBudget(contentHeight int, expanded bool, contentWidth int) string {
	if contentHeight <= 0 || m.snapshot == nil {
		return ""
	}
	layout := aggregateGridLayoutForSnapshot(m.snapshot, contentWidth)
	return m.renderDashboardSectionsWithBudgetAndLayout(contentHeight, expanded, contentWidth, layout)
}

func (m Model) renderDashboardSectionsWithBudgetAndLayout(contentHeight int, expanded bool, contentWidth int, layout aggregateGridLayout) string {
	if contentHeight <= 0 {
		return ""
	}

	detailCaps := []int{
		partitionLineCapacity(len(m.snapshot.Partitions), expanded),
		userLineCapacity(len(m.snapshot.Users), expanded),
		pendingReasonLineCapacity(len(m.snapshot.PendingReasons), expanded),
	}
	lines := m.schedulerSummaryLines(m.snapshot, !expanded, contentWidth)
	lines, separatorLines, detailBudgets := allocateSectionLineBudgets(contentHeight, lines, detailCaps)
	if expanded && (len(m.snapshot.Partitions) == 0 || detailBudgets[0] < widePartitionMinimumLines) {
		lines = m.schedulerSummaryLines(m.snapshot, true, contentWidth)
		lines, separatorLines, detailBudgets = allocateSectionLineBudgets(contentHeight, lines, detailCaps)
	}

	if detailBudgets[0] > 0 {
		if separatorLines > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, m.renderPartitionLinesWithBudgetLayout(detailBudgets[0], expanded, contentWidth, layout)...)
	}
	if detailBudgets[1] > 0 {
		if separatorLines > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, m.renderUserLinesWithBudgetLayout(detailBudgets[1], expanded, contentWidth, layout)...)
	}
	if detailBudgets[2] > 0 {
		if separatorLines > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, m.renderPendingReasonLinesWithBudgetLayout(detailBudgets[2], expanded, contentWidth, layout)...)
	}

	lines = clipLines(lines, contentHeight)
	lines = fitLinesToWidth(lines, contentWidth)
	return strings.Join(lines, "\n")
}

func allocateSectionLineBudgets(contentHeight int, summaryLines []string, detailCaps []int) ([]string, int, []int) {
	activeDetailSections := 0
	for _, cap := range detailCaps {
		if cap > 0 {
			activeDetailSections++
		}
	}
	reservedDetailLines := max(min(contentHeight-1, activeDetailSections), 0)
	summaryBudget := contentHeight - reservedDetailLines
	if len(summaryLines) > summaryBudget {
		summaryLines = clipLines(summaryLines, summaryBudget)
	}

	separatorLines := 0
	if contentHeight-len(summaryLines) >= 3*activeDetailSections {
		separatorLines = activeDetailSections
	}
	detailBudgets := allocateLineBudgets(contentHeight-len(summaryLines)-separatorLines, detailCaps)
	return summaryLines, separatorLines, detailBudgets
}

func partitionLineCapacity(rowCount int, expanded bool) int {
	if rowCount == 0 {
		return 0
	}
	if expanded {
		return rowCount + 4
	}
	return rowCount + 2
}

func userLineCapacity(rowCount int, expanded bool) int {
	if rowCount == 0 {
		return 0
	}
	if expanded {
		return rowCount + 3
	}
	return rowCount + 1
}

func pendingReasonLineCapacity(rowCount int, expanded bool) int {
	if rowCount == 0 {
		return 0
	}
	if expanded {
		return rowCount + 2
	}
	return rowCount + 1
}

func allocateLineBudgets(total int, caps []int) []int {
	budgets := make([]int, len(caps))
	for total > 0 {
		advanced := false
		for i, cap := range caps {
			if total == 0 {
				break
			}
			if budgets[i] >= cap {
				continue
			}
			budgets[i]++
			total--
			advanced = true
		}
		if !advanced {
			break
		}
	}
	return budgets
}

func visibleRowsForBudget(totalRows, rowBudget, overhead int) int {
	if totalRows == 0 || rowBudget <= overhead {
		return 0
	}
	return min(totalRows, rowBudget-overhead)
}

func viewTitle(name string, totalRows, visibleRows int) string {
	hiddenRows := totalRows - visibleRows
	if hiddenRows <= 0 {
		return fmt.Sprintf("%s · %d", name, totalRows)
	}
	if visibleRows == 0 {
		return fmt.Sprintf("%s · %d hidden", name, hiddenRows)
	}
	return fmt.Sprintf("%s · %d shown · %d hidden", name, visibleRows, hiddenRows)
}

func stabilizedFrameWidth(width int) int {
	if width <= 0 {
		return 0
	}
	if width <= frameRightGutter {
		return width
	}
	return width - frameRightGutter
}

func clipToViewport(s string, width, height int) string {
	if width <= 0 || height <= 0 {
		return ""
	}
	lines := strings.Split(s, "\n")
	clipped := len(lines) > height
	if len(lines) > height {
		lines = lines[:height]
	}
	if clipped && len(lines) > 0 {
		lines[len(lines)-1] = truncateRunes(viewportClipText, width)
	}
	for i := range lines {
		lines[i] = truncateRunes(lines[i], width)
		if pad := width - lipgloss.Width(lines[i]); pad > 0 {
			lines[i] += strings.Repeat(" ", pad)
		}
	}
	for len(lines) < height {
		lines = append(lines, strings.Repeat(" ", width))
	}
	return strings.Join(lines, "\n")
}

func clipToHeight(s string, maxLines int) string {
	if maxLines <= 0 {
		return ""
	}
	lines := strings.Split(s, "\n")
	if len(lines) <= maxLines {
		return s
	}
	return strings.Join(lines[:maxLines], "\n")
}

func pinFooterToBottom(top, footer string, height int) string {
	if height <= 0 {
		return ""
	}
	footerLines := []string{}
	if footer != "" {
		footerLines = strings.Split(footer, "\n")
	}
	topLines := []string{}
	if top != "" {
		topLines = strings.Split(top, "\n")
	}

	if height == 1 {
		if len(topLines)+len(footerLines) > 1 {
			return viewportClipText
		}
		if len(topLines) == 1 {
			return topLines[0]
		}
		if len(footerLines) == 1 {
			return footerLines[0]
		}
		return ""
	}

	maxTopLines := max(height-len(footerLines), 0)
	clipped := len(topLines) > maxTopLines
	if clipped {
		topLines = topLines[:maxTopLines]
		if len(topLines) > 0 {
			topLines[len(topLines)-1] = viewportClipText
		}
	}
	for len(topLines) < maxTopLines {
		topLines = append(topLines, "")
	}

	all := append(topLines, footerLines...)
	if len(all) > height {
		all = all[:height]
		all[len(all)-1] = viewportClipText
	} else if clipped && maxTopLines == 0 && len(all) > 0 {
		all[len(all)-1] = viewportClipText
	}
	if len(all) == 0 {
		return ""
	}
	return strings.Join(all, "\n")
}

func lineCount(s string) int {
	if s == "" {
		return 0
	}
	return strings.Count(s, "\n") + 1
}

func fitLinesToWidth(lines []string, width int) []string {
	if width <= 0 {
		return lines
	}
	out := make([]string, len(lines))
	for i, line := range lines {
		out[i] = truncateRunes(line, width)
	}
	return out
}

func clipLines(lines []string, maxLines int) []string {
	if maxLines <= 0 || len(lines) == 0 {
		return nil
	}
	if len(lines) <= maxLines {
		return lines
	}
	return lines[:maxLines]
}
