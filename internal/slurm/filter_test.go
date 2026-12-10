package slurm

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/olliecrow/slurm_monitor/internal/transport"
)

func TestScopeFilterMatchingAndSummary(t *testing.T) {
	empty := ScopeFilter{}
	if !empty.Empty() || empty.Summary() != "" {
		t.Fatalf("expected empty filter, got empty=%t summary=%q", empty.Empty(), empty.Summary())
	}
	if !empty.MatchNodePartitions("") || !empty.MatchQueueRow("gpu", "alice") {
		t.Fatal("empty filter should match all nodes and rows")
	}

	f := ScopeFilter{Partitions: []string{"gpu", "highmem"}, Users: []string{"alice"}}
	if f.Empty() {
		t.Fatal("expected non-empty filter")
	}
	if got := f.Summary(); got != "partition=gpu,highmem user=alice" {
		t.Fatalf("unexpected summary %q", got)
	}
	if !f.MatchNodePartitions("cpu*,gpu") || !f.MatchNodePartitions("gpu*") {
		t.Fatal("expected node partition token matching with trailing * stripped")
	}
	if f.MatchNodePartitions("cpu*,gpu-dev") || f.MatchNodePartitions("") {
		t.Fatal("expected non-matching or empty node partitions to fail")
	}
	if !f.MatchQueueRow("gpu", "alice") {
		t.Fatal("expected exact partition+user match")
	}
	if f.MatchQueueRow("cpu", "alice") || f.MatchQueueRow("gpu", "bob") {
		t.Fatal("expected mismatched partition or user to fail")
	}
}

func TestCollectorAppliesClientSideFilterWithoutInterpolatingCommands(t *testing.T) {
	nodesRaw := strings.Join([]string{
		"NodeName=node-gpu CPUAlloc=8 CPUEfctv=32 CPUTot=32 State=MIXED CfgTRES=cpu=32,gres/gpu=4 AllocTRES=cpu=8,gres/gpu=1 Partitions=gpu*,shared",
		"NodeName=node-cpu CPUAlloc=4 CPUEfctv=16 CPUTot=16 State=MIXED CfgTRES=cpu=16 AllocTRES=cpu=4 Partitions=cpu*",
		"NodeName=node-other CPUAlloc=0 CPUEfctv=8 CPUTot=8 State=IDLE CfgTRES=cpu=8 AllocTRES= Partitions=batch",
	}, "\n")
	queueRaw := strings.Join([]string{
		"1001|RUNNING|alice|gpu|8|32G|cpu=8,gres/gpu=1|None",
		"1002|PENDING|alice|gpu|4|16G|N/A|Resources",
		"1003|PENDING|bob|gpu|4|16G|N/A|Resources",
		"1004|PENDING|alice|cpu|4|16G|N/A|Priority",
		"1005|RUNNING|bob|cpu|4|16G|cpu=4|None",
	}, "\n")

	var probedRoots []string
	tr := &probeCountingTransport{
		runFn: func(_ context.Context, command string) (transport.RunResult, error) {
			if strings.Contains(command, "__SLURM_MONITOR_BEGIN__") {
				return transport.RunResult{
					Stdout: "__SLURM_MONITOR_BEGIN__\n" + nodesRaw + "\n__SLURM_MONITOR_SPLIT__\n" + queueRaw + "\n",
				}, nil
			}
			probedRoots = append(probedRoots, extractForLoopItems(command)...)
			return transport.RunResult{
				Stdout: "__SLURM_MONITOR_JOB__1002\nJobId=1002 ReqTRES=cpu=4,gres/gpu=2\n",
			}, nil
		},
	}

	filter := ScopeFilter{Partitions: []string{"gpu"}, Users: []string{"alice"}}
	collector := NewCollectorWithFilter(tr, time.Second, filter)
	snap, err := collector.Collect(context.Background())
	if err != nil {
		t.Fatalf("Collect failed: %v", err)
	}

	// Only node-gpu matched Partitions=gpu* (trailing * stripped).
	if snap.Available.TotalNodes != 1 || snap.Available.SchedulableNodes != 1 || snap.Available.CPU != 24 || snap.Available.GPU != 3 {
		t.Fatalf("unexpected filtered available resources: %+v", snap.Available)
	}
	// Only alice's gpu jobs (1001 running + 1002 pending) are included.
	if snap.Queue.RunningGPUJobs != 1 || snap.Queue.PendingGPUJobs != 1 || snap.Queue.TotalJobs() != 2 {
		t.Fatalf("unexpected filtered queue summary: %+v", snap.Queue)
	}
	if snap.Queue.ResourceLoad.PendingGPU != 2 {
		t.Fatalf("expected probed pending GPU count 2 for filtered job 1002, got %d", snap.Queue.ResourceLoad.PendingGPU)
	}
	if len(snap.Users) != 1 || snap.Users[0].User != "alice" {
		t.Fatalf("unexpected filtered users: %+v", snap.Users)
	}
	if len(snap.Partitions) != 1 || snap.Partitions[0].Name != "gpu" {
		t.Fatalf("unexpected filtered partitions: %+v", snap.Partitions)
	}
	// Only job 1002 should be probed; bob/gpu (1003) and alice/cpu (1004) must NOT be probed.
	if len(probedRoots) != 1 || probedRoots[0] != "1002" {
		t.Fatalf("expected only filtered pending root 1002 to be probed, got %v", probedRoots)
	}

	// Verify user-supplied filter values are NEVER interpolated into remote commands.
	injectFilter := ScopeFilter{Partitions: []string{"gpu;touch /tmp/pwn"}, Users: []string{"alice$(id)"}}
	tr2 := &probeCountingTransport{
		runFn: func(_ context.Context, command string) (transport.RunResult, error) {
			if strings.Contains(command, "touch") || strings.Contains(command, "$(id)") {
				t.Fatalf("filter values leaked into remote command: %q", command)
			}
			return transport.RunResult{
				Stdout: "__SLURM_MONITOR_BEGIN__\n" + nodesRaw + "\n__SLURM_MONITOR_SPLIT__\n" + queueRaw + "\n",
			}, nil
		},
	}
	collector2 := NewCollectorWithFilter(tr2, time.Second, injectFilter)
	snap2, err := collector2.Collect(context.Background())
	if err != nil {
		t.Fatalf("Collect with metachar filter failed: %v", err)
	}
	if snap2.Queue.TotalJobs() != 0 || snap2.Available.TotalNodes != 0 {
		t.Fatalf("expected zero matches for metachar filter, got queue=%+v avail=%+v", snap2.Queue, snap2.Available)
	}
	if tr2.calls != 1 {
		t.Fatalf("expected no fallback probes when no pending rows match filter, got %d calls", tr2.calls)
	}
}
