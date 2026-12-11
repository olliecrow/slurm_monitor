package slurm

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/olliecrow/slurm_monitor/internal/transport"
)

type nodeFields struct {
	nodeName   string
	state      string
	cpuEfctv   string
	cpuTot     string
	cpuAlloc   string
	cfgTRES    string
	allocTRES  string
	gres       string
	gresUsed   string
	partitions string
}

const (
	seenNodeName uint16 = 1 << iota
	seenState
	seenCPUEfctv
	seenCPUTot
	seenCPUAlloc
	seenCfgTRES
	seenAllocTRES
	seenGres
	seenGresUsed
	seenPartitions
)

func parseAvailableResources(raw string) (AvailableResources, error) {
	return parseAvailableResourcesFiltered(raw, ScopeFilter{})
}

func parseAvailableResourcesFiltered(raw string, filter ScopeFilter) (AvailableResources, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.EqualFold(trimmed, "No nodes in the system") {
		return AvailableResources{}, nil
	}

	var available AvailableResources
	seenNodes := make(map[string]struct{})
	lineIndex := 0
	for line := range strings.SplitSeq(raw, "\n") {
		lineIndex++
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := parseNodeLine(line)
		nodeName := transport.CleanText(fields.nodeName)
		if nodeName == "" {
			return AvailableResources{}, fmt.Errorf("node row %d: missing NodeName", lineIndex)
		}
		if _, seen := seenNodes[nodeName]; seen {
			continue
		}
		seenNodes[nodeName] = struct{}{}
		if fields.state == "" {
			return AvailableResources{}, fmt.Errorf("node row %d: missing State", lineIndex)
		}
		cpuTotalRaw := fields.cpuEfctv
		if cpuTotalRaw == "" {
			cpuTotalRaw = fields.cpuTot
		}
		if cpuTotalRaw == "" || fields.cpuAlloc == "" {
			return AvailableResources{}, fmt.Errorf("node row %d: missing CPU capacity fields", lineIndex)
		}
		if !filter.MatchNodePartitions(fields.partitions) {
			continue
		}

		available.TotalNodes++
		if !nodeIsSchedulable(fields.state) {
			continue
		}
		available.SchedulableNodes++
		available.CPU += max(0, parseInt(cpuTotalRaw)-parseInt(fields.cpuAlloc))

		gpuTotal := parseGPUCount(fields.cfgTRES)
		if gpuTotal == 0 {
			gpuTotal = parseGPUCount(fields.gres)
		}
		gpuAlloc := parseGPUCount(fields.allocTRES)
		if gpuAlloc == 0 {
			gpuAlloc = parseGPUCount(fields.gresUsed)
		}
		available.GPU += max(0, gpuTotal-gpuAlloc)
	}
	return available, nil
}

// parseNodeLine scans a single-line scontrol node record into a stack struct,
// keeping only the first occurrence of each key so free-form Reason= or Comment=
// tokens later in the line cannot overwrite earlier node fields.
func parseNodeLine(line string) nodeFields {
	var f nodeFields
	var seen uint16
	for token := range strings.FieldsSeq(line) {
		key, val, ok := strings.Cut(token, "=")
		if !ok {
			continue
		}
		switch key {
		case "NodeName":
			if seen&seenNodeName == 0 {
				seen |= seenNodeName
				f.nodeName = val
			}
		case "State":
			if seen&seenState == 0 {
				seen |= seenState
				f.state = val
			}
		case "CPUEfctv":
			if seen&seenCPUEfctv == 0 {
				seen |= seenCPUEfctv
				f.cpuEfctv = val
			}
		case "CPUTot":
			if seen&seenCPUTot == 0 {
				seen |= seenCPUTot
				f.cpuTot = val
			}
		case "CPUAlloc":
			if seen&seenCPUAlloc == 0 {
				seen |= seenCPUAlloc
				f.cpuAlloc = val
			}
		case "CfgTRES":
			if seen&seenCfgTRES == 0 {
				seen |= seenCfgTRES
				f.cfgTRES = val
			}
		case "AllocTRES":
			if seen&seenAllocTRES == 0 {
				seen |= seenAllocTRES
				f.allocTRES = val
			}
		case "Gres":
			if seen&seenGres == 0 {
				seen |= seenGres
				f.gres = val
			}
		case "GresUsed":
			if seen&seenGresUsed == 0 {
				seen |= seenGresUsed
				f.gresUsed = val
			}
		case "Partitions":
			if seen&seenPartitions == 0 {
				seen |= seenPartitions
				f.partitions = val
			}
		}
	}
	return f
}

func nodeIsSchedulable(rawState string) bool {
	state := strings.ToUpper(strings.TrimSpace(rawState))
	base, rest, hasFlags := strings.Cut(state, "+")
	if base != "IDLE" && base != "MIXED" {
		return false
	}
	if !hasFlags {
		return true
	}
	for flag := range strings.SplitSeq(rest, "+") {
		if flag != "DYNAMIC" && flag != "DYNAMIC_NORM" && flag != "CLOUD" {
			return false
		}
	}
	return true
}

type queueData struct {
	Queue          QueueSummary
	Partitions     []PartitionSummary
	Users          []UserSummary
	PendingReasons []PendingReasonSummary
	Jobs           []JobSummary
}

type jobSummaryKey struct {
	jobID     string
	user      string
	partition string
	state     string
	reason    string
}

func parseQueueLines(raw string, pendingGPUCountByJobRoot map[string]int) (queueData, error) {
	return parseQueueLinesFiltered(raw, pendingGPUCountByJobRoot, ScopeFilter{})
}

func parseQueueLinesFiltered(raw string, pendingGPUCountByJobRoot map[string]int, filter ScopeFilter) (queueData, error) {
	users := make(map[string]*UserSummary)
	partitions := make(map[string]*PartitionSummary)
	pendingReasons := make(map[string]*PendingReasonSummary)
	jobs := make(map[jobSummaryKey]*JobSummary)
	var queue QueueSummary

	lineIndex := 0
	for line := range strings.SplitSeq(raw, "\n") {
		lineIndex++
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts, fieldCount := splitQueueRow(line)
		if fieldCount < 8 {
			return queueData{}, fmt.Errorf("queue row %d: expected 8 fields, got %d", lineIndex, fieldCount)
		}
		for i := range parts {
			parts[i] = transport.CleanText(parts[i])
		}
		jobID := strings.TrimSpace(parts[0])
		state := strings.ToUpper(strings.TrimSpace(parts[1]))
		user := strings.TrimSpace(parts[2])
		partition := strings.TrimSpace(parts[3])
		cpuReq := max(0, parseInt(strings.TrimSpace(parts[4])))
		memReq := strings.TrimSpace(parts[5])
		gresReq := strings.TrimSpace(parts[6])
		reason := strings.TrimSpace(parts[7])
		if jobID == "" {
			jobID = "<unknown>"
		}
		if user == "" {
			user = "<unknown>"
		}
		if partition == "" {
			partition = "<unknown>"
		}
		if !filter.MatchQueueRow(partition, user) {
			continue
		}

		rootID := rootJobID(jobID)
		stateClass := classifyQueueState(state)
		gpuReq := parseGPUCount(gresReq)
		isGPUJob := gpuReq > 0
		memReqMB := 0
		if stateClass == "pending" {
			if reason == "" || strings.EqualFold(reason, "N/A") {
				reason = "<unknown>"
			}
			memReqMB = parseMemRequestMB(memReq, cpuReq)
			if !isGPUJob {
				if fallbackGPUCount := pendingGPUCountByJobRoot[rootID]; fallbackGPUCount > 0 {
					isGPUJob = true
					gpuReq = fallbackGPUCount
				}
			}
		} else {
			reason = ""
		}

		addQueueItem(&queue, stateClass, cpuReq, gpuReq, isGPUJob)
		partSummary := partitions[partition]
		if partSummary == nil {
			partSummary = &PartitionSummary{Name: partition}
			partitions[partition] = partSummary
		}
		addQueueItem(&partSummary.Queue, stateClass, cpuReq, gpuReq, isGPUJob)

		if stateClass == "pending" {
			reasonSummary := pendingReasons[reason]
			if reasonSummary == nil {
				reasonSummary = &PendingReasonSummary{Reason: reason}
				pendingReasons[reason] = reasonSummary
			}
			reasonSummary.Tasks++
			reasonSummary.CPU += cpuReq
			reasonSummary.GPU += gpuReq
		}

		switch stateClass {
		case "running":
			u := users[user]
			if u == nil {
				u = &UserSummary{User: user}
				users[user] = u
			}
			u.RunningCPU += cpuReq
			u.RunningGPU += gpuReq
			if isGPUJob {
				u.RunningGPUJobs++
			} else {
				u.RunningCPUJobs++
			}
		case "pending":
			u := users[user]
			if u == nil {
				u = &UserSummary{User: user}
				users[user] = u
			}
			if isGPUJob {
				u.PendingGPUJobs++
			} else {
				u.PendingCPUJobs++
			}
			u.PendingCPU += cpuReq
			u.PendingMemMB += memReqMB
			u.PendingGPU += gpuReq
		}
		jobKey := jobSummaryKey{
			jobID:     rootID,
			user:      user,
			partition: partition,
			state:     state,
			reason:    reason,
		}
		job := jobs[jobKey]
		if job == nil {
			job = &JobSummary{
				JobID:     jobKey.jobID,
				User:      user,
				Partition: partition,
				State:     state,
				Reason:    reason,
			}
			jobs[jobKey] = job
		}
		job.Tasks++
		job.CPU += cpuReq
		job.GPU += gpuReq
	}

	outUsers := make([]UserSummary, 0, len(users))
	for _, v := range users {
		outUsers = append(outUsers, *v)
	}
	outPartitions := make([]PartitionSummary, 0, len(partitions))
	for _, partition := range partitions {
		q := partition.Queue
		if q.RunningCPUJobs == 0 && q.RunningGPUJobs == 0 && q.PendingCPUJobs == 0 && q.PendingGPUJobs == 0 {
			continue
		}
		outPartitions = append(outPartitions, *partition)
	}
	outJobs := make([]JobSummary, 0, len(jobs))
	for _, job := range jobs {
		outJobs = append(outJobs, *job)
	}
	outPendingReasons := make([]PendingReasonSummary, 0, len(pendingReasons))
	for _, reason := range pendingReasons {
		outPendingReasons = append(outPendingReasons, *reason)
	}

	return queueData{
		Queue:          queue,
		Partitions:     outPartitions,
		Users:          outUsers,
		PendingReasons: outPendingReasons,
		Jobs:           outJobs,
	}, nil
}

func addQueueItem(queue *QueueSummary, stateClass string, cpu, gpu int, isGPUJob bool) {
	switch stateClass {
	case "running":
		if isGPUJob {
			queue.RunningGPUJobs++
		} else {
			queue.RunningCPUJobs++
		}
		queue.ResourceLoad.RunningCPU += cpu
		queue.ResourceLoad.RunningGPU += gpu
	case "pending":
		if isGPUJob {
			queue.PendingGPUJobs++
		} else {
			queue.PendingCPUJobs++
		}
		queue.ResourceLoad.PendingCPU += cpu
		queue.ResourceLoad.PendingGPU += gpu
	default:
		queue.Other++
	}
}

func splitQueueRow(line string) ([8]string, int) {
	var fields [8]string
	line = strings.TrimSpace(line)
	line = strings.TrimSuffix(line, "|")
	for i := range 7 {
		idx := strings.IndexByte(line, '|')
		if idx < 0 {
			fields[i] = line
			return fields, i + 1
		}
		fields[i] = line[:idx]
		line = line[idx+1:]
	}
	fields[7] = line
	return fields, 8
}

func rootJobID(jobID string) string {
	jobID = strings.TrimSpace(jobID)
	if jobID == "" {
		return ""
	}
	if idx := strings.IndexByte(jobID, '_'); idx > 0 && strings.IndexByte(jobID[:idx], '+') < 0 {
		base := strings.TrimSpace(jobID[:idx])
		if plusIdx := strings.IndexByte(jobID[idx+1:], '+'); plusIdx >= 0 {
			jobID = base + jobID[idx+1+plusIdx:]
		} else {
			jobID = base
		}
	}
	if idx := strings.IndexByte(jobID, '.'); idx > 0 {
		jobID = jobID[:idx]
	}
	return strings.TrimSpace(jobID)
}

func classifyQueueState(state string) string {
	switch {
	case strings.Contains(state, "PENDING"):
		return "pending"
	case strings.Contains(state, "RUNNING"):
		return "running"
	case strings.Contains(state, "COMPLETING"):
		return "running"
	case strings.Contains(state, "CONFIGURING"):
		return "running"
	default:
		return "other"
	}
}

func parseInt(v string) int {
	if v == "" {
		return 0
	}
	i := 0
	if v[0] == '-' {
		i = 1
	}
	start := i
	for i < len(v) && v[i] >= '0' && v[i] <= '9' {
		i++
	}
	if i == start {
		return 0
	}
	n, err := strconv.Atoi(v[:i])
	if err != nil {
		return 0
	}
	return n
}

func parseUnsignedInt(s string) (int, bool) {
	if s == "" {
		return 0, false
	}
	n := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < '0' || c > '9' {
			return 0, false
		}
		if n > (math.MaxInt-int(c-'0'))/10 {
			return 0, false
		}
		n = n*10 + int(c-'0')
	}
	return n, true
}

func parseGPUCount(tres string) int {
	if tres == "" {
		return 0
	}
	genericTotal := 0
	typedTotal := 0
	hasGeneric := false
	for part := range strings.SplitSeq(tres, ",") {
		count, typed, ok := parseGPUToken(part)
		if !ok {
			continue
		}
		if typed {
			typedTotal += count
			continue
		}
		hasGeneric = true
		genericTotal += count
	}
	if hasGeneric {
		return genericTotal
	}
	return typedTotal
}

func parseGPUToken(part string) (count int, typed bool, ok bool) {
	rest := strings.TrimSpace(part)
	if strings.HasPrefix(rest, "gres/") {
		rest = rest[len("gres/"):]
	}
	if !strings.HasPrefix(rest, "gpu") {
		return 0, false, false
	}
	rest = rest[len("gpu"):]
	if len(rest) == 0 || (rest[0] != ':' && rest[0] != '=') {
		return 0, false, false
	}
	if idx := strings.IndexByte(rest, '('); idx >= 0 {
		rest = rest[:idx]
	}
	sepIdx := strings.LastIndexAny(rest, ":=")
	if sepIdx < 0 {
		return 0, false, false
	}
	if sepIdx > 0 {
		if rest[0] != ':' {
			return 0, false, false
		}
		typeSpec := rest[1:sepIdx]
		if typeSpec == "" || strings.IndexByte(typeSpec, '=') >= 0 {
			return 0, false, false
		}
		typed = true
	}
	count, ok = parseUnsignedInt(rest[sepIdx+1:])
	if !ok {
		return 0, false, false
	}
	return count, typed, true
}

func parseMemRequestMB(raw string, cpuCount int) int {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.EqualFold(raw, "N/A") {
		return 0
	}
	// Slurm appends c/n for per-CPU/per-node memory requests.
	last := raw[len(raw)-1]
	unit := byte(0)
	numPart := raw
	perCPU := last == 'c' || last == 'C'
	switch last {
	case 'c', 'C', 'n', 'N':
		numPart = raw[:len(raw)-1]
	}
	if len(numPart) == 0 {
		return 0
	}
	last = numPart[len(numPart)-1]
	switch last {
	case 'K', 'k', 'M', 'm', 'G', 'g', 'T', 't', 'P', 'p':
		unit = last
		numPart = numPart[:len(numPart)-1]
	}
	value, ok := parseNonNegativeFloat(numPart)
	if !ok || value <= 0 {
		return 0
	}
	var megabytes float64
	switch unit {
	case 'K', 'k':
		megabytes = value / 1024
	case 'M', 'm', 0:
		megabytes = value
	case 'G', 'g':
		megabytes = value * 1024
	case 'T', 't':
		megabytes = value * 1024 * 1024
	case 'P', 'p':
		megabytes = value * 1024 * 1024 * 1024
	}
	if perCPU && cpuCount > 0 {
		megabytes *= float64(cpuCount)
	}
	if math.IsNaN(megabytes) || math.IsInf(megabytes, 0) || megabytes <= 0 {
		return 0
	}
	if megabytes >= float64(math.MaxInt) {
		return math.MaxInt
	}
	return int(megabytes)
}

func parseNonNegativeFloat(s string) (float64, bool) {
	if s == "" {
		return 0, false
	}
	seenDigit := false
	seenDot := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= '0' && c <= '9' {
			seenDigit = true
			continue
		}
		if c == '.' && !seenDot {
			seenDot = true
			continue
		}
		return 0, false
	}
	if !seenDigit {
		return 0, false
	}
	val, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(val) || math.IsInf(val, 0) || val < 0 {
		return 0, false
	}
	return val, true
}
