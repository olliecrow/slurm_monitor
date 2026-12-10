package slurm

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/olliecrow/slurm_monitor/internal/transport"
)

func TestCombinedCollectCommandIncludesNodesAndExpandedQueue(t *testing.T) {
	if !strings.HasPrefix(combinedCollectCommand, "printf '__SLURM_MONITOR_BEGIN__") {
		t.Fatal("missing begin marker")
	}
	if !strings.Contains(combinedCollectCommand, "scontrol show nodes --oneliner") {
		t.Fatalf("collect command must include read-only node data: %q", combinedCollectCommand)
	}
	if !strings.Contains(combinedCollectCommand, "__SLURM_MONITOR_SPLIT__") {
		t.Fatalf("collect command must delimit node and queue data: %q", combinedCollectCommand)
	}
	if !strings.Contains(combinedCollectCommand, "squeue -h -r ") {
		t.Fatalf("queue collect command must include squeue -r to expand arrays: %q", combinedCollectCommand)
	}
	if !strings.Contains(combinedCollectCommand, "tres-alloc:|") {
		t.Fatalf("queue collect command must include untruncated tres-alloc output: %q", combinedCollectCommand)
	}
	if !strings.Contains(combinedCollectCommand, "Partition:|") {
		t.Fatalf("queue collect command must include partition data: %q", combinedCollectCommand)
	}
	if !strings.Contains(combinedCollectCommand, "Reason:|") {
		t.Fatalf("queue collect command must include untruncated pending reasons: %q", combinedCollectCommand)
	}
	if strings.Contains(combinedCollectCommand, "%b") {
		t.Fatalf("queue collect command must not rely on %%b for GPU totals: %q", combinedCollectCommand)
	}
}

func TestSplitCombinedOutput(t *testing.T) {
	nodes, queue, err := splitCombinedOutput("Welcome\n__SLURM_MONITOR_BEGIN__\nNodeName=node-a\n__SLURM_MONITOR_SPLIT__\n1001|RUNNING")
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if nodes != "NodeName=node-a" || queue != "1001|RUNNING" {
		t.Fatalf("unexpected split output: nodes=%q queue=%q", nodes, queue)
	}
	if _, _, err := splitCombinedOutput("__SLURM_MONITOR_BEGIN__\nmissing split marker"); err == nil {
		t.Fatal("expected missing marker error")
	}
}

func TestFillPendingGPURequestCachePrunesStaleRoots(t *testing.T) {
	c := &Collector{
		pendingGPUCountByJobRoot: map[string]int{
			"1001": 2,
			"2002": 0,
		},
	}

	queueRaw := "2002_1|PENDING|alice|cpu|1|4G|N/A|Priority"
	c.fillPendingGPURequestCache(context.Background(), queueRaw)

	if len(c.pendingGPUCountByJobRoot) != 1 {
		t.Fatalf("expected exactly one cached root after prune, got %d", len(c.pendingGPUCountByJobRoot))
	}
	if _, ok := c.pendingGPUCountByJobRoot["2002"]; !ok {
		t.Fatalf("expected active root to remain cached")
	}
	if _, ok := c.pendingGPUCountByJobRoot["1001"]; ok {
		t.Fatalf("expected stale root to be pruned")
	}
}

func TestExtractPendingJobRootsAcceptsTrailingDelimiter(t *testing.T) {
	roots := extractPendingJobRoots("2002_1|PENDING|alice|cpu|1|4G|N/A|Priority|")
	if len(roots) != 1 || roots[0] != "2002" {
		t.Fatalf("unexpected pending roots: %v", roots)
	}
}

type probeCountingTransport struct {
	calls    int
	commands []string
	runFn    func(ctx context.Context, command string) (transport.RunResult, error)
}

func (t *probeCountingTransport) Run(ctx context.Context, command string) (transport.RunResult, error) {
	t.calls++
	t.commands = append(t.commands, command)
	if t.runFn != nil {
		return t.runFn(ctx, command)
	}
	return transport.RunResult{}, nil
}

func (t *probeCountingTransport) Describe() string {
	return "probe-counter"
}

func TestFillPendingGPURequestCacheOnlyProbesMissingDetailsWithinLimit(t *testing.T) {
	var lines []string
	lines = append(lines, "1|PENDING|alice|gpu|1|4G|cpu=1,mem=4G,gres/gpu=1|Resources")
	lines = append(lines, "2|PENDING|alice|cpu|1|4G|cpu=1,mem=4G|Priority")
	for i := 3; i < 3+maxPendingGPUProbesPerCollect+4; i++ {
		lines = append(lines, fmt.Sprintf("%d|PENDING|alice|gpu|1|4G|N/A|Resources", i))
	}

	var probedRoots []string
	tr := &probeCountingTransport{
		runFn: func(_ context.Context, command string) (transport.RunResult, error) {
			roots := extractForLoopItems(command)
			probedRoots = append(probedRoots, roots...)
			var sb strings.Builder
			for _, root := range roots {
				fmt.Fprintf(&sb, "%s%s\nJobId=%s ReqTRES=cpu=1,gres/gpu=1\n", jobProbeMarker, root, root)
			}
			return transport.RunResult{Stdout: sb.String()}, nil
		},
	}
	collector := NewCollector(tr, time.Second)
	collector.fillPendingGPURequestCache(context.Background(), strings.Join(lines, "\n"))

	if tr.calls != 1 {
		t.Fatalf("expected 1 batched probe transport call, got %d", tr.calls)
	}
	if len(probedRoots) != maxPendingGPUProbesPerCollect {
		t.Fatalf("expected %d bounded fallback probes in batch, got %d (%v)", maxPendingGPUProbesPerCollect, len(probedRoots), probedRoots)
	}
	if _, ok := collector.pendingGPUCountByJobRoot["1"]; ok {
		t.Fatalf("job with complete GPU details must not be probed")
	}
	if _, ok := collector.pendingGPUCountByJobRoot["2"]; ok {
		t.Fatalf("job with complete CPU-only details must not be probed")
	}
	for _, root := range probedRoots {
		if got := collector.pendingGPUCountByJobRoot[root]; got != 1 {
			t.Fatalf("expected cached GPU count 1 for %s, got %d", root, got)
		}
	}
}

func TestFillPendingGPURequestCacheTimeoutPreservesCachedRoots(t *testing.T) {
	tr := &probeCountingTransport{
		runFn: func(context.Context, string) (transport.RunResult, error) {
			return transport.RunResult{}, context.DeadlineExceeded
		},
	}
	collector := NewCollector(tr, time.Second)
	collector.pendingGPUCountByJobRoot["9000"] = 4
	collector.pendingGPUCountByJobRoot["8000"] = 2

	queueRaw := strings.Join([]string{
		"1000|PENDING|alice|gpu|4|16G|N/A|Resources",
		"9000|PENDING|bob|gpu|8|32G|N/A|Resources",
	}, "\n")

	collector.fillPendingGPURequestCache(context.Background(), queueRaw)

	if got, ok := collector.pendingGPUCountByJobRoot["9000"]; !ok || got != 4 {
		t.Fatalf("expected cached root 9000 to survive timeout, got ok=%t val=%d", ok, got)
	}
	if _, ok := collector.pendingGPUCountByJobRoot["8000"]; ok {
		t.Fatalf("expected inactive root 8000 to be pruned")
	}
	if _, ok := collector.pendingGPUCountByJobRoot["1000"]; ok {
		t.Fatalf("expected timed-out root 1000 not to be poisoned in cache")
	}
}

func TestFillPendingGPURequestCacheAcceptsHetJobAndAvoidsStarvation(t *testing.T) {
	queueRaw := strings.Join([]string{
		"invalid;id|PENDING|alice|gpu|4|16G|N/A|Resources",
		"notanumber|PENDING|alice|gpu|4|16G|N/A|Resources",
		"1000|PENDING|alice|gpu|4|16G|N/A|Resources",
		"1001|PENDING|alice|gpu|4|16G|N/A|Resources",
		"1002|PENDING|alice|gpu|4|16G|N/A|Resources",
		"1003|PENDING|alice|gpu|4|16G|N/A|Resources",
		"12345+0|PENDING|bob|gpu|4|16G|N/A|Resources",
		"2000|PENDING|carol|cpu|2|8G|N/A|Priority",
	}, "\n")

	poll := 0
	var batches [][]string
	tr := &probeCountingTransport{
		runFn: func(_ context.Context, command string) (transport.RunResult, error) {
			poll++
			roots := extractForLoopItems(command)
			batches = append(batches, roots)
			var sb strings.Builder
			for _, root := range roots {
				fmt.Fprintf(&sb, "%s%s\n", jobProbeMarker, root)
				switch {
				case root == "12345+0":
					sb.WriteString("JobId=12345+0 ReqTRES=cpu=4,mem=16G,gres/gpu:a100=2\n")
				case root == "2000":
					sb.WriteString("JobId=2000 ReqTRES=cpu=2,mem=8G\n")
				case root == "1000" && poll >= 3:
					sb.WriteString("JobId=1000 ReqTRES=cpu=4,gres/gpu=1\n")
				default:
					// Empty section simulates vanished/unreadable job.
				}
			}
			return transport.RunResult{Stdout: sb.String()}, nil
		},
	}

	collector := NewCollector(tr, time.Second)

	// Poll 1: invalid IDs skipped; 1000..1003 probed and return empty sections.
	collector.fillPendingGPURequestCache(context.Background(), queueRaw)
	if len(batches) != 1 || strings.Join(batches[0], ",") != "1000,1001,1002,1003" {
		t.Fatalf("unexpected poll 1 batch: %v", batches)
	}
	for _, root := range []string{"1000", "1001", "1002", "1003"} {
		if _, ok := collector.pendingGPUCountByJobRoot[root]; ok {
			t.Fatalf("empty probe section for %s must not poison cache with 0", root)
		}
	}

	// Poll 2: failing roots are suppressed so hetjob 12345+0 and 2000 are not starved.
	collector.fillPendingGPURequestCache(context.Background(), queueRaw)
	if len(batches) != 2 || strings.Join(batches[1], ",") != "12345+0,2000" {
		t.Fatalf("unexpected poll 2 batch: %v", batches)
	}
	if got, ok := collector.pendingGPUCountByJobRoot["12345+0"]; !ok || got != 2 {
		t.Fatalf("expected hetjob 12345+0 cached with 2 GPUs, got ok=%t val=%d", ok, got)
	}
	if got, ok := collector.pendingGPUCountByJobRoot["2000"]; !ok || got != 0 {
		t.Fatalf("expected CPU-only JobId=2000 cached as 0 GPUs, got ok=%t val=%d", ok, got)
	}

	// Poll 3: cooled-down transiently failed roots retry and 1000 recovers.
	collector.fillPendingGPURequestCache(context.Background(), queueRaw)
	if len(batches) != 3 {
		t.Fatalf("expected poll 3 retry batch, got %d calls", len(batches))
	}
	if got, ok := collector.pendingGPUCountByJobRoot["1000"]; !ok || got != 1 {
		t.Fatalf("expected transiently failed root 1000 to recover with 1 GPU, got ok=%t val=%d", ok, got)
	}
}

func TestSplitCombinedOutputHandlesCRLF(t *testing.T) {
	raw := "Welcome\r\n__SLURM_MONITOR_BEGIN__\r\nNodeName=node-a CPUAlloc=0 CPUTot=8 State=IDLE\r\n__SLURM_MONITOR_SPLIT__\r\n1001|RUNNING|alice|cpu|1|4G|cpu=1|None\r\n"
	nodes, queue, err := splitCombinedOutput(raw)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if strings.Contains(nodes, "\r") || strings.Contains(queue, "\r") {
		t.Fatalf("expected CRLF normalized, got nodes=%q queue=%q", nodes, queue)
	}
	if nodes != "NodeName=node-a CPUAlloc=0 CPUTot=8 State=IDLE" {
		t.Fatalf("unexpected nodes=%q", nodes)
	}
	if queue != "1001|RUNNING|alice|cpu|1|4G|cpu=1|None" {
		t.Fatalf("unexpected queue=%q", queue)
	}

	parsed := parseBatchedJobProbes("__SLURM_MONITOR_JOB__12345+0\r\nJobId=12345+0 ReqTRES=cpu=4,gres/gpu=2\r\n", []string{"12345+0"})
	if res := parsed["12345+0"]; !res.found || res.gpuCount != 2 {
		t.Fatalf("expected CRLF batched probe to parse 2 GPUs, got %+v", res)
	}
}

func TestSplitRejectsMissingBeginMarker(t *testing.T) {
	if _, _, err := splitCombinedOutput("NodeName=node-a\n__SLURM_MONITOR_SPLIT__\n"); err == nil {
		t.Fatal("expected begin marker error")
	}
}

func TestCollectorCommandsAreStrictlyReadOnlyAllowlist(t *testing.T) {
	tr := &probeCountingTransport{
		runFn: func(_ context.Context, command string) (transport.RunResult, error) {
			if strings.Contains(command, "__SLURM_MONITOR_BEGIN__") {
				return transport.RunResult{
					Stdout: strings.Join([]string{
						"__SLURM_MONITOR_BEGIN__",
						"NodeName=node-a CPUAlloc=0 CPUEfctv=16 State=IDLE CfgTRES=cpu=16,gres/gpu=2 AllocTRES=",
						"__SLURM_MONITOR_SPLIT__",
						"12345+0|PENDING|alice|gpu|4|16G|N/A|Resources",
						"12346|PENDING|bob|gpu|4|16G|N/A|Resources",
					}, "\n"),
				}, nil
			}
			return transport.RunResult{
				Stdout: strings.Join([]string{
					"__SLURM_MONITOR_JOB__12345+0",
					"JobId=12345+0 ReqTRES=cpu=4,gres/gpu=2",
					"__SLURM_MONITOR_JOB__12346",
					"JobId=12346 ReqTRES=cpu=4,gres/gpu=1",
				}, "\n"),
			}, nil
		},
	}

	collector := NewCollector(tr, time.Second)
	snap, err := collector.Collect(context.Background())
	if err != nil {
		t.Fatalf("Collect failed: %v", err)
	}
	if snap.Queue.PendingGPUJobs != 2 || snap.Queue.ResourceLoad.PendingGPU != 3 {
		t.Fatalf("unexpected snapshot queue: %+v", snap.Queue)
	}
	if len(tr.commands) != 2 {
		t.Fatalf("expected 2 transport commands (collect + batched probe), got %d", len(tr.commands))
	}

	forbidden := []string{
		"scancel", "sbatch", "srun", "salloc", "sacctmgr",
		"scontrol update", "scontrol hold", "scontrol release",
		"scontrol requeue", "scontrol suspend", "scontrol resume",
	}
	for _, cmd := range tr.commands {
		for _, bad := range forbidden {
			if strings.Contains(cmd, bad) {
				t.Fatalf("command %q contains forbidden mutating token %q", cmd, bad)
			}
		}
		for _, segment := range splitShellSegments(cmd) {
			fields := strings.Fields(segment)
			if len(fields) == 0 {
				continue
			}
			switch fields[0] {
			case "printf", "for", "true", "done":
				continue
			case "do":
				fields = fields[1:]
				if len(fields) == 0 {
					continue
				}
			}
			switch fields[0] {
			case "printf", "true":
				continue
			case "squeue":
				continue
			case "scontrol":
				if len(fields) < 2 || fields[1] != "show" {
					t.Fatalf("scontrol command must be read-only 'scontrol show', got %q in %q", segment, cmd)
				}
			default:
				t.Fatalf("command segment %q is not in read-only allowlist (full command: %q)", segment, cmd)
			}
		}
	}
}

func extractForLoopItems(command string) []string {
	after, ok := strings.CutPrefix(command, "for j in ")
	if !ok {
		return nil
	}
	itemsPart, _, ok := strings.Cut(after, ";")
	if !ok {
		return nil
	}
	return strings.Fields(itemsPart)
}

func splitShellSegments(cmd string) []string {
	replaced := strings.NewReplacer("&&", "\n", "||", "\n", ";", "\n").Replace(cmd)
	var out []string
	for line := range strings.SplitSeq(replaced, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

func TestCollectorCollectErrorPaths(t *testing.T) {
	// Transport error.
	c1 := NewCollector(&probeCountingTransport{
		runFn: func(context.Context, string) (transport.RunResult, error) {
			return transport.RunResult{}, context.DeadlineExceeded
		},
	}, time.Second)
	if _, err := c1.Collect(context.Background()); err == nil || !strings.Contains(err.Error(), "collect snapshot") {
		t.Fatalf("expected transport error, got %v", err)
	}

	// Missing markers error.
	c2 := NewCollector(&probeCountingTransport{
		runFn: func(context.Context, string) (transport.RunResult, error) {
			return transport.RunResult{Stdout: "bad output"}, nil
		},
	}, time.Second)
	if _, err := c2.Collect(context.Background()); err == nil || !strings.Contains(err.Error(), "begin marker missing") {
		t.Fatalf("expected begin marker error, got %v", err)
	}

	// Malformed node line error.
	c3 := NewCollector(&probeCountingTransport{
		runFn: func(context.Context, string) (transport.RunResult, error) {
			return transport.RunResult{Stdout: "__SLURM_MONITOR_BEGIN__\nState=IDLE\n__SLURM_MONITOR_SPLIT__\n"}, nil
		},
	}, time.Second)
	if _, err := c3.Collect(context.Background()); err == nil || !strings.Contains(err.Error(), "parse available resources") {
		t.Fatalf("expected node parse error, got %v", err)
	}

	// Malformed queue line error.
	c4 := NewCollector(&probeCountingTransport{
		runFn: func(context.Context, string) (transport.RunResult, error) {
			return transport.RunResult{Stdout: "__SLURM_MONITOR_BEGIN__\nNo nodes in the system\n__SLURM_MONITOR_SPLIT__\n1001|RUNNING\n"}, nil
		},
	}, time.Second)
	if _, err := c4.Collect(context.Background()); err == nil || !strings.Contains(err.Error(), "parse queue") {
		t.Fatalf("expected queue parse error, got %v", err)
	}
}
