package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/olliecrow/slurm_monitor/internal/slurm"
)

func (m Model) sortedPartitions() []slurm.PartitionSummary {
	if m.snapshotSorted {
		return m.snapshot.Partitions
	}
	partitions := append([]slurm.PartitionSummary(nil), m.snapshot.Partitions...)
	slurm.SortPartitionsForDisplay(partitions)
	return partitions
}

func (m Model) sortedUsers() []slurm.UserSummary {
	if m.snapshotSorted {
		return m.snapshot.Users
	}
	users := append([]slurm.UserSummary(nil), m.snapshot.Users...)
	slurm.SortUsersForDisplay(users)
	return users
}

func (m Model) sortedPendingReasons() []slurm.PendingReasonSummary {
	if m.snapshotSorted {
		return m.snapshot.PendingReasons
	}
	reasons := append([]slurm.PendingReasonSummary(nil), m.snapshot.PendingReasons...)
	slurm.SortPendingReasonsForDisplay(reasons)
	return reasons
}

func (m Model) renderPendingReasonLinesWithBudget(rowBudget int, wide bool, contentWidth int) []string {
	if m.snapshot == nil || rowBudget <= 0 {
		return nil
	}
	layout := aggregateGridLayoutForSnapshot(m.snapshot, contentWidth)
	return m.renderPendingReasonLinesWithBudgetLayout(rowBudget, wide, contentWidth, layout)
}

func (m Model) renderPendingReasonLinesWithBudgetLayout(rowBudget int, wide bool, contentWidth int, layout aggregateGridLayout) []string {
	if m.snapshot == nil || rowBudget <= 0 {
		return nil
	}
	reasons := m.sortedPendingReasons()
	tableHeader := wide && rowBudget >= 3
	overhead := 1
	if tableHeader {
		overhead = 2
	}
	visibleRows := visibleRowsForBudget(len(reasons), rowBudget, overhead)
	lines := []string{m.sectionTitle(viewTitle("Why jobs are pending", len(reasons), visibleRows))}
	if tableHeader {
		tableWidth := min(contentWidth, max(pendingReasonTableWidth(reasons[:visibleRows]), layout.width()))
		lines = append(lines, m.styles.heading.Render(pendingReasonHeaderLine(tableWidth)))
		for _, reason := range reasons[:visibleRows] {
			lines = append(lines, pendingReasonRowLine(reason, tableWidth))
		}
	} else {
		for _, reason := range reasons[:visibleRows] {
			lines = append(lines, compactPendingReasonSummaryLine(reason, contentWidth))
		}
	}
	return fitLinesToWidth(clipLines(lines, rowBudget), contentWidth)
}

func (m Model) renderPartitionLinesWithBudget(rowBudget int, wide bool, contentWidth int) []string {
	if m.snapshot == nil || rowBudget <= 0 {
		return nil
	}
	layout := aggregateGridLayoutForSnapshot(m.snapshot, contentWidth)
	return m.renderPartitionLinesWithBudgetLayout(rowBudget, wide, contentWidth, layout)
}

func (m Model) renderPartitionLinesWithBudgetLayout(rowBudget int, wide bool, contentWidth int, layout aggregateGridLayout) []string {
	if m.snapshot == nil || rowBudget <= 0 {
		return nil
	}
	partitions := m.sortedPartitions()
	tableHeader := wide && rowBudget >= widePartitionMinimumLines
	overhead := 2
	if tableHeader {
		overhead = 4
	}
	visibleRows := visibleRowsForBudget(len(partitions), rowBudget, overhead)
	title := "Partitions"
	if !tableHeader {
		title += " · jobs: running / pending"
	}
	lines := []string{m.sectionTitle(viewTitle(title, len(partitions), visibleRows))}
	if tableHeader {
		lines = append(lines, m.styles.heading.Render(layout.groupHeaderLine()))
		lines = append(lines, m.styles.heading.Render(layout.subheaderLine("Partition")))
		lines = append(lines, m.styles.total.Render(layout.rowLine("All partitions", m.snapshot.Queue)))
		for _, partition := range partitions[:visibleRows] {
			lines = append(lines, layout.rowLine(partition.Name, partition.Queue))
		}
	} else {
		if rowBudget >= 2 {
			lines = append(lines, m.styles.total.Render(compactAggregateRowLine("All partitions", m.snapshot.Queue, layout, contentWidth)))
		}
		for _, partition := range partitions[:visibleRows] {
			lines = append(lines, compactAggregateRowLine(partition.Name, partition.Queue, layout, contentWidth))
		}
	}
	return fitLinesToWidth(clipLines(lines, rowBudget), contentWidth)
}

func (m Model) renderUserLinesWithBudget(rowBudget int, expanded bool, contentWidth int) []string {
	if m.snapshot == nil || rowBudget <= 0 {
		return nil
	}
	layout := aggregateGridLayoutForSnapshot(m.snapshot, contentWidth)
	return m.renderUserLinesWithBudgetLayout(rowBudget, expanded, contentWidth, layout)
}

func (m Model) renderUserLinesWithBudgetLayout(rowBudget int, expanded bool, contentWidth int, layout aggregateGridLayout) []string {
	if m.snapshot == nil || rowBudget <= 0 {
		return nil
	}
	users := m.sortedUsers()

	totalUsers := len(users)
	tableHeader := expanded && rowBudget >= 4
	overhead := 1
	if tableHeader {
		overhead = 3
	}
	visibleRows := visibleRowsForBudget(totalUsers, rowBudget, overhead)
	visibleUsers := users[:visibleRows]
	title := "Users"
	if !tableHeader {
		title += " · jobs: running / pending"
	}
	lines := []string{m.sectionTitle(viewTitle(title, totalUsers, visibleRows))}

	if tableHeader {
		lines = append(lines, m.styles.heading.Render(layout.groupHeaderLine()))
		lines = append(lines, m.styles.heading.Render(layout.subheaderLine("User")))
		for _, u := range visibleUsers {
			lines = append(lines, layout.rowLine(u.User, userQueueSummary(u)))
		}
		lines = clipLines(lines, rowBudget)
		return fitLinesToWidth(lines, contentWidth)
	}

	for _, u := range visibleUsers {
		lines = append(lines, compactAggregateRowLine(u.User, userQueueSummary(u), layout, contentWidth))
	}
	lines = clipLines(lines, rowBudget)
	return fitLinesToWidth(lines, contentWidth)
}

type aggregateGridLayout struct {
	nameWidth     int
	valueWidth    [8]int
	jobValueWidth [4]int
}

var aggregateSubheadings = [8]string{
	"Running", "Pending",
	"Running", "Pending",
	"In use", "Requested",
	"In use", "Requested",
}

var aggregateGroupHeadings = [4]string{"CPU-only jobs", "GPU jobs", "CPU cores", "GPUs"}

func aggregateGridLayoutForSnapshot(snapshot *slurm.Snapshot, contentWidth int) aggregateGridLayout {
	layout := aggregateGridLayout{nameWidth: aggregateNameMinWidth}
	for i, heading := range aggregateSubheadings {
		layout.valueWidth[i] = len(heading)
	}
	for i := range layout.jobValueWidth {
		layout.jobValueWidth[i] = 1
	}

	preferredNameWidth := aggregateNameMinWidth
	include := func(name string, q slurm.QueueSummary) {
		preferredNameWidth = max(preferredNameWidth, min(aggregateNameMaxWidth, lipgloss.Width(name)))
		values := aggregateValues(q)
		for i, value := range values {
			w := len(value)
			layout.valueWidth[i] = max(layout.valueWidth[i], w)
			if i < len(layout.jobValueWidth) {
				layout.jobValueWidth[i] = max(layout.jobValueWidth[i], w)
			}
		}
	}
	include("All partitions", snapshot.Queue)
	for _, partition := range snapshot.Partitions {
		include(partition.Name, partition.Queue)
	}
	for _, user := range snapshot.Users {
		include(user.User, userQueueSummary(user))
	}
	for group := range len(aggregateGroupHeadings) {
		pairWidth := max(layout.valueWidth[2*group], layout.valueWidth[2*group+1])
		layout.valueWidth[2*group] = pairWidth
		layout.valueWidth[2*group+1] = pairWidth
	}
	for group := range 2 {
		pairWidth := max(layout.jobValueWidth[2*group], layout.jobValueWidth[2*group+1])
		layout.jobValueWidth[2*group] = pairWidth
		layout.jobValueWidth[2*group+1] = pairWidth
	}

	layout.nameWidth = preferredNameWidth
	if layout.width() > contentWidth {
		layout.nameWidth = aggregateNameMinWidth
	}
	return layout
}

func (l aggregateGridLayout) width() int {
	width := l.nameWidth + aggregateNameGap
	for i, valueWidth := range l.valueWidth {
		width += valueWidth
		if i == len(l.valueWidth)-1 {
			continue
		}
		if i%2 == 1 {
			width += aggregateGroupGap
		} else {
			width += aggregateColumnGap
		}
	}
	return width
}

func (l aggregateGridLayout) groupHeaderLine() string {
	var b strings.Builder
	b.WriteString(strings.Repeat(" ", l.nameWidth+aggregateNameGap))
	for group, label := range aggregateGroupHeadings {
		if group > 0 {
			b.WriteString(strings.Repeat(" ", aggregateGroupGap))
		}
		pairWidth := l.valueWidth[2*group] + aggregateColumnGap + l.valueWidth[2*group+1]
		b.WriteString(centerText(label, pairWidth))
	}
	return b.String()
}

func (l aggregateGridLayout) subheaderLine(nameLabel string) string {
	values := aggregateSubheadings
	return l.line(nameLabel, values, false)
}

func (l aggregateGridLayout) rowLine(name string, q slurm.QueueSummary) string {
	return l.line(name, aggregateValues(q), true)
}

func (l aggregateGridLayout) line(name string, values [8]string, rightAlign bool) string {
	var b strings.Builder
	b.WriteString(padRight(truncateRunes(name, l.nameWidth), l.nameWidth))
	b.WriteString(strings.Repeat(" ", aggregateNameGap))
	for i, value := range values {
		if i > 0 {
			gap := aggregateColumnGap
			if i%2 == 0 {
				gap = aggregateGroupGap
			}
			b.WriteString(strings.Repeat(" ", gap))
		}
		if rightAlign {
			b.WriteString(padLeft(value, l.valueWidth[i]))
		} else {
			b.WriteString(centerText(value, l.valueWidth[i]))
		}
	}
	return b.String()
}

func aggregateValues(q slurm.QueueSummary) [8]string {
	return [8]string{
		formatCount(q.RunningCPUJobs),
		formatCount(q.PendingCPUJobs),
		formatCount(q.RunningGPUJobs),
		formatCount(q.PendingGPUJobs),
		formatCount(q.ResourceLoad.RunningCPU),
		formatCount(q.ResourceLoad.PendingCPU),
		formatCount(q.ResourceLoad.RunningGPU),
		formatCount(q.ResourceLoad.PendingGPU),
	}
}

func compactAggregateRowLine(name string, q slurm.QueueSummary, layout aggregateGridLayout, contentWidth int) string {
	values := aggregateValues(q)
	metrics := fmt.Sprintf(
		"CPU-only %s / %s   GPU %s / %s",
		padLeft(values[0], layout.jobValueWidth[0]),
		padLeft(values[1], layout.jobValueWidth[1]),
		padLeft(values[2], layout.jobValueWidth[2]),
		padLeft(values[3], layout.jobValueWidth[3]),
	)
	nameWidth := min(layout.nameWidth, max(1, contentWidth-len(metrics)-aggregateNameGap))
	return padRight(truncateRunes(name, nameWidth), nameWidth) + strings.Repeat(" ", aggregateNameGap) + metrics
}

func pendingReasonHeaderLine(contentWidth int) string {
	reasonWidth, taskWidth, resourceWidth := pendingReasonColumnWidths(contentWidth)
	return padRight("Reason", reasonWidth) + " " +
		padLeft("Affected tasks", taskWidth) + " " +
		padLeft("Requested CPUs", resourceWidth) + " " +
		padLeft("Requested GPUs", resourceWidth)
}

func pendingReasonRowLine(reason slurm.PendingReasonSummary, contentWidth int) string {
	reasonWidth, taskWidth, resourceWidth := pendingReasonColumnWidths(contentWidth)
	label := truncatePendingReason(pendingReasonLabel(reason.Reason), reasonWidth)
	return padRight(label, reasonWidth) + " " +
		padLeft(formatCount(reason.Tasks), taskWidth) + " " +
		padLeft(formatCount(reason.CPU), resourceWidth) + " " +
		padLeft(formatCount(reason.GPU), resourceWidth)
}

func compactPendingReasonSummaryLine(reason slurm.PendingReasonSummary, contentWidth int) string {
	resources := fmt.Sprintf("%s, %s, %s", countNoun(reason.Tasks, "task"), countNoun(reason.CPU, "CPU"), countNoun(reason.GPU, "GPU"))
	labelWidth := max(0, contentWidth-len(resources)-1)
	label := truncatePendingReason(pendingReasonLabel(reason.Reason), labelWidth)
	return joinWithPaddingKeepRight(label, resources, contentWidth)
}

func pendingReasonColumnWidths(contentWidth int) (int, int, int) {
	return max(18, contentWidth-pendingReasonTaskWidth-2*pendingReasonResourceWidth-pendingReasonColumnGaps), pendingReasonTaskWidth, pendingReasonResourceWidth
}

func pendingReasonTableWidth(reasons []slurm.PendingReasonSummary) int {
	reasonWidth := 18
	for _, reason := range reasons {
		reasonWidth = max(reasonWidth, lipgloss.Width(pendingReasonLabel(reason.Reason)))
	}
	return reasonWidth + pendingReasonTaskWidth + 2*pendingReasonResourceWidth + pendingReasonColumnGaps
}

func pendingReasonLabel(reason string) string {
	switch reason {
	case "BeginTime":
		return "Waiting for scheduled start time"
	case "Dependency":
		return "Waiting for dependency"
	case "DependencyNeverSatisfied":
		return "Dependency cannot be satisfied"
	case "JobArrayTaskLimit":
		return "Job array task limit reached"
	case "Priority":
		return "Waiting behind higher-priority jobs"
	case "ReqNodeNotAvail":
		return "Required node unavailable"
	case "Resources":
		return "Waiting for resources"
	}

	const unavailablePrefix = "ReqNodeNotAvail,"
	if after, ok := strings.CutPrefix(reason, unavailablePrefix); ok {
		detail := strings.TrimSpace(after)
		if detail != "" {
			return "Required node unavailable: " + detail
		}
		return "Required node unavailable"
	}
	return reason
}

func truncatePendingReason(reason string, maxWidth int) string {
	if maxWidth <= 0 || lipgloss.Width(reason) <= maxWidth {
		return truncateRunes(reason, maxWidth)
	}

	truncated := truncateRunes(reason, maxWidth)
	words := strings.Fields(strings.TrimSuffix(truncated, "…"))
	if len(words) < 2 {
		return truncated
	}

	words = words[:len(words)-1]
	const trailingConnectors = " a an and are by for in is of on or the to with "
	for len(words) > 1 {
		last := strings.ToLower(strings.Trim(words[len(words)-1], ",.:;"))
		if !strings.Contains(trailingConnectors, " "+last+" ") {
			break
		}
		words = words[:len(words)-1]
	}
	candidate := strings.Join(words, " ") + "…"
	if lipgloss.Width(candidate) >= maxWidth/2 {
		return candidate
	}
	return truncated
}

func userQueueSummary(u slurm.UserSummary) slurm.QueueSummary {
	return slurm.QueueSummary{
		RunningCPUJobs: u.RunningCPUJobs,
		RunningGPUJobs: u.RunningGPUJobs,
		PendingCPUJobs: u.PendingCPUJobs,
		PendingGPUJobs: u.PendingGPUJobs,
		ResourceLoad: slurm.ResourceTotals{
			RunningCPU: u.RunningCPU,
			RunningGPU: u.RunningGPU,
			PendingCPU: u.PendingCPU,
			PendingGPU: u.PendingGPU,
		},
	}
}

func (m Model) schedulerSummaryLines(snapshot *slurm.Snapshot, includeResources bool, contentWidth int) []string {
	q := snapshot.Queue
	runningJobs := q.RunningCPUJobs + q.RunningGPUJobs
	pendingJobs := q.PendingCPUJobs + q.PendingGPUJobs
	title := fmt.Sprintf("Queue · %s jobs · %s running · %s pending", formatCount(q.TotalJobs()), formatCount(runningJobs), formatCount(pendingJobs))
	if q.Other > 0 {
		title += fmt.Sprintf(" · %s other", formatCount(q.Other))
	}
	lines := []string{m.sectionTitle(title)}
	if !includeResources {
		return append(lines, availabilitySummaryLines(snapshot.Available, contentWidth)...)
	}
	return append(lines, resourceSummaryLines(q.ResourceLoad, snapshot.Available, contentWidth)...)
}

func availabilitySummaryLines(available slurm.AvailableResources, contentWidth int) []string {
	cpuText := fmt.Sprintf("CPU cores · %s", formatCount(available.CPU))
	gpuText := fmt.Sprintf("GPUs · %s", formatCount(available.GPU))
	combined := fmt.Sprintf("Available now · %s   %s", cpuText, gpuText)
	if lipgloss.Width(combined) <= contentWidth {
		return []string{combined}
	}
	return []string{
		"Available now",
		cpuText + " available",
		gpuText + " available",
	}
}

func resourceSummaryLines(resources slurm.ResourceTotals, available slurm.AvailableResources, contentWidth int) []string {
	runningCPU := formatCount(resources.RunningCPU)
	pendingCPU := formatCount(resources.PendingCPU)
	availableCPU := formatCount(available.CPU)
	runningGPU := formatCount(resources.RunningGPU)
	pendingGPU := formatCount(resources.PendingGPU)
	availableGPU := formatCount(available.GPU)
	cpuText := fmt.Sprintf("CPU cores · %s in use · %s requested · %s available", runningCPU, pendingCPU, availableCPU)
	gpuText := fmt.Sprintf("GPUs · %s in use · %s requested · %s available", runningGPU, pendingGPU, availableGPU)
	combined := fmt.Sprintf("Resources · %s   %s", cpuText, gpuText)
	if lipgloss.Width(combined) <= contentWidth {
		return []string{combined}
	}
	concise := fmt.Sprintf(
		"Resources · in use / requested / free · CPU cores · %s / %s / %s · GPUs · %s / %s / %s",
		runningCPU, pendingCPU, availableCPU, runningGPU, pendingGPU, availableGPU,
	)
	if lipgloss.Width(concise) <= contentWidth {
		return []string{concise}
	}
	split := []string{"Resources · " + cpuText, strings.Repeat(" ", lipgloss.Width("Resources · ")) + gpuText}
	if lipgloss.Width(split[0]) <= contentWidth && lipgloss.Width(split[1]) <= contentWidth {
		return split
	}
	return []string{
		"Resources · in use / requested / free",
		fmt.Sprintf("CPU cores · %s / %s / %s", runningCPU, pendingCPU, availableCPU),
		fmt.Sprintf("GPUs · %s / %s / %s", runningGPU, pendingGPU, availableGPU),
	}
}
