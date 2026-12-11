package slurm

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/olliecrow/slurm_monitor/internal/transport"
)

const (
	// -r expands each array task onto its own row, so task and resource totals
	// do not undercount arrays. tres-alloc supplies Slurm's running and pending
	// TRES values. The trailing colons prevent -O from truncating TRES and reasons.
	combinedCollectCommand = `printf '__SLURM_MONITOR_BEGIN__\n' && scontrol show nodes --oneliner && printf '\n__SLURM_MONITOR_SPLIT__\n' && squeue -h -r -O "JobID:|,State:|,UserName:|,Partition:|,NumCPUs:|,MinMemory:|,tres-alloc:|,Reason:|"`

	jobProbeMarker = "__SLURM_MONITOR_JOB__"

	maxPendingGPUProbesPerCollect = 4
	maxPendingGPUProbeSkipPolls   = 8
)

type probeFailureState struct {
	failures  int
	retryPoll uint64
}

type Collector struct {
	transport                transport.Transport
	commandTimeout           time.Duration
	filter                   ScopeFilter
	pendingGPUCountByJobRoot map[string]int
	pendingGPUProbeFailed    map[string]probeFailureState
	probeCollectSeq          uint64
}

func NewCollector(t transport.Transport, commandTimeout time.Duration) *Collector {
	return NewCollectorWithFilter(t, commandTimeout, ScopeFilter{})
}

func NewCollectorWithFilter(t transport.Transport, commandTimeout time.Duration, filter ScopeFilter) *Collector {
	return &Collector{
		transport:                t,
		commandTimeout:           commandTimeout,
		filter:                   filter.Clone(),
		pendingGPUCountByJobRoot: make(map[string]int),
		pendingGPUProbeFailed:    make(map[string]probeFailureState),
	}
}

func (c *Collector) Collect(ctx context.Context) (Snapshot, error) {
	raw, err := c.runWithTimeout(ctx, combinedCollectCommand)
	if err != nil {
		return Snapshot{}, fmt.Errorf("collect snapshot: %w", err)
	}
	nodesRaw, queueRaw, err := splitCombinedOutput(raw)
	if err != nil {
		return Snapshot{}, err
	}
	available, err := parseAvailableResourcesFiltered(nodesRaw, c.filter)
	if err != nil {
		return Snapshot{}, fmt.Errorf("parse available resources: %w", err)
	}
	probeCtx, cancelProbes := context.WithTimeout(ctx, c.commandTimeout)
	c.fillPendingGPURequestCache(probeCtx, queueRaw)
	cancelProbes()
	queueData, err := parseQueueLinesFiltered(queueRaw, c.pendingGPUCountByJobRoot, c.filter)
	if err != nil {
		return Snapshot{}, fmt.Errorf("parse queue: %w", err)
	}

	return Snapshot{
		Queue:          queueData.Queue,
		Available:      available,
		Partitions:     queueData.Partitions,
		Users:          queueData.Users,
		PendingReasons: queueData.PendingReasons,
		Jobs:           queueData.Jobs,
		Filter:         c.filter.Clone(),
		CollectedAt:    time.Now(),
	}, nil
}

func splitCombinedOutput(raw string) (nodes string, queue string, err error) {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	_, raw, found := strings.Cut(raw, "__SLURM_MONITOR_BEGIN__\n")
	if !found {
		return "", "", fmt.Errorf("unexpected collector output format: begin marker missing")
	}
	const marker = "__SLURM_MONITOR_SPLIT__"
	parts := strings.SplitN(raw, marker, 2)
	if len(parts) != 2 {
		return "", "", fmt.Errorf("unexpected collector output format: split marker missing")
	}
	return strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1]), nil
}

func (c *Collector) runWithTimeout(ctx context.Context, command string) (string, error) {
	cmdCtx, cancel := context.WithTimeout(ctx, c.commandTimeout)
	defer cancel()

	res, err := c.transport.Run(cmdCtx, command)
	if err != nil {
		return "", err
	}
	return strings.TrimRight(res.Stdout, "\n"), nil
}

func (c *Collector) fillPendingGPURequestCache(ctx context.Context, queueRaw string) {
	if c.pendingGPUCountByJobRoot == nil {
		c.pendingGPUCountByJobRoot = make(map[string]int)
	}
	if c.pendingGPUProbeFailed == nil {
		c.pendingGPUProbeFailed = make(map[string]probeFailureState)
	}
	c.probeCollectSeq++

	roots := extractPendingJobRootsFiltered(queueRaw, c.filter)
	active := make(map[string]struct{}, len(roots))
	for _, root := range roots {
		active[root] = struct{}{}
	}
	defer func() {
		for root := range c.pendingGPUCountByJobRoot {
			if _, ok := active[root]; !ok {
				delete(c.pendingGPUCountByJobRoot, root)
			}
		}
		for root := range c.pendingGPUProbeFailed {
			if _, ok := active[root]; !ok {
				delete(c.pendingGPUProbeFailed, root)
			}
		}
	}()

	batch := c.selectPendingGPUProbeBatch(roots)
	if len(batch) == 0 || c.transport == nil {
		return
	}

	raw, err := c.runWithTimeout(ctx, buildBatchedJobProbeCommand(batch))
	if err != nil {
		return
	}

	results := parseBatchedJobProbes(raw, batch)
	for _, root := range batch {
		if res, ok := results[root]; ok && res.found {
			c.pendingGPUCountByJobRoot[root] = res.gpuCount
			delete(c.pendingGPUProbeFailed, root)
			continue
		}
		state := c.pendingGPUProbeFailed[root]
		state.failures++
		skipPolls := min(1<<min(state.failures-1, 3), maxPendingGPUProbeSkipPolls)
		state.retryPoll = c.probeCollectSeq + uint64(skipPolls) + 1
		c.pendingGPUProbeFailed[root] = state
	}
}

func (c *Collector) selectPendingGPUProbeBatch(roots []string) []string {
	var fresh []string
	var retry []string
	for _, root := range roots {
		if _, ok := c.pendingGPUCountByJobRoot[root]; ok {
			continue
		}
		if !isValidJobRootID(root) {
			continue
		}
		failState, failed := c.pendingGPUProbeFailed[root]
		if !failed {
			fresh = append(fresh, root)
			continue
		}
		if c.probeCollectSeq >= failState.retryPoll {
			retry = append(retry, root)
		}
	}

	if len(retry) > 1 {
		sort.Slice(retry, func(i, j int) bool {
			fi := c.pendingGPUProbeFailed[retry[i]].failures
			fj := c.pendingGPUProbeFailed[retry[j]].failures
			if fi != fj {
				return fi < fj
			}
			return retry[i] < retry[j]
		})
	}

	batch := make([]string, 0, maxPendingGPUProbesPerCollect)
	for _, root := range fresh {
		if len(batch) >= maxPendingGPUProbesPerCollect {
			return batch
		}
		batch = append(batch, root)
	}
	for _, root := range retry {
		if len(batch) >= maxPendingGPUProbesPerCollect {
			return batch
		}
		batch = append(batch, root)
	}
	return batch
}

func buildBatchedJobProbeCommand(roots []string) string {
	return fmt.Sprintf(
		`for j in %s; do printf '%s%%s\n' "$j"; scontrol show job -o "$j" 2>/dev/null || true; done`,
		strings.Join(roots, " "),
		jobProbeMarker,
	)
}

type jobProbeResult struct {
	found    bool
	gpuCount int
}

func parseBatchedJobProbes(raw string, requested []string) map[string]jobProbeResult {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	allowed := make(map[string]struct{}, len(requested))
	for _, root := range requested {
		allowed[root] = struct{}{}
	}

	results := make(map[string]jobProbeResult, len(requested))
	currentRoot := ""
	for line := range strings.SplitSeq(raw, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, jobProbeMarker) {
			candidate := strings.TrimPrefix(trimmed, jobProbeMarker)
			if _, ok := allowed[candidate]; ok {
				currentRoot = candidate
			} else {
				currentRoot = ""
			}
			continue
		}
		if currentRoot == "" {
			continue
		}
		hasJobID := strings.Contains(trimmed, "JobId=")
		reqTRES := extractReqTRES(trimmed)
		if !hasJobID && reqTRES == "" {
			continue
		}
		res := results[currentRoot]
		gpuCount := parseGPUCount(reqTRES)
		if !res.found || (res.gpuCount == 0 && gpuCount > 0) {
			res.found = true
			res.gpuCount = gpuCount
			results[currentRoot] = res
		}
	}
	return results
}

func extractPendingJobRoots(queueRaw string) []string {
	return extractPendingJobRootsFiltered(queueRaw, ScopeFilter{})
}

func extractPendingJobRootsFiltered(queueRaw string, filter ScopeFilter) []string {
	set := make(map[string]struct{})
	for line := range strings.SplitSeq(queueRaw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts, fieldCount := splitQueueRow(line)
		if fieldCount < 8 {
			continue
		}
		state := strings.ToUpper(strings.TrimSpace(transport.CleanText(parts[1])))
		if !strings.Contains(state, "PENDING") {
			continue
		}
		user := strings.TrimSpace(transport.CleanText(parts[2]))
		if user == "" {
			user = "<unknown>"
		}
		partition := strings.TrimSpace(transport.CleanText(parts[3]))
		if partition == "" {
			partition = "<unknown>"
		}
		if !filter.MatchQueueRow(partition, user) {
			continue
		}
		tresAlloc := strings.TrimSpace(transport.CleanText(parts[6]))
		if tresAlloc != "" && !strings.EqualFold(tresAlloc, "N/A") {
			continue
		}
		root := rootJobID(transport.CleanText(parts[0]))
		if root == "" {
			continue
		}
		set[root] = struct{}{}
	}

	out := make([]string, 0, len(set))
	for root := range set {
		out = append(out, root)
	}
	sort.Strings(out)
	return out
}

func extractReqTRES(raw string) string {
	_, after, ok := strings.Cut(raw, "ReqTRES=")
	if !ok {
		return ""
	}
	fields := strings.Fields(after)
	if len(fields) == 0 {
		return ""
	}
	return fields[0]
}

func isValidJobRootID(id string) bool {
	base, offset, hasPlus := strings.Cut(id, "+")
	if !isNumericJobID(base) {
		return false
	}
	if !hasPlus {
		return true
	}
	return isNumericJobID(offset)
}

func isNumericJobID(id string) bool {
	if id == "" {
		return false
	}
	for _, r := range id {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}
