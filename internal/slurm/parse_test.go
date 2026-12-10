package slurm

import (
	"fmt"
	"strings"
	"testing"
)

func TestParseAvailableResourcesCountsOnlySchedulableCapacity(t *testing.T) {
	raw := strings.Join([]string{
		"NodeName=idle CPUAlloc=0 CPUEfctv=64 CPUTot=72 State=IDLE CfgTRES=cpu=64,gres/gpu=4 AllocTRES=cpu=0,gres/gpu=0",
		"NodeName=mixed CPUAlloc=40 CPUEfctv=64 CPUTot=64 State=MIXED CfgTRES=cpu=64,gres/gpu=4 AllocTRES=cpu=40,gres/gpu=2",
		"NodeName=dynamic CPUAlloc=8 CPUEfctv=32 CPUTot=32 State=MIXED+DYNAMIC_NORM Gres=gpu:a100:2 GresUsed=gpu:a100:1(IDX:0)",
		"NodeName=allocated CPUAlloc=32 CPUEfctv=64 CPUTot=64 State=ALLOCATED CfgTRES=cpu=64,gres/gpu=8 AllocTRES=cpu=32,gres/gpu=2",
		"NodeName=draining CPUAlloc=8 CPUEfctv=64 CPUTot=64 State=MIXED+DRAIN CfgTRES=cpu=64,gres/gpu=8 AllocTRES=cpu=8,gres/gpu=1",
		"NodeName=unresponsive CPUAlloc=0 CPUEfctv=64 CPUTot=64 State=IDLE* CfgTRES=cpu=64,gres/gpu=8 AllocTRES=cpu=0,gres/gpu=0",
		"NodeName=idle CPUAlloc=0 CPUEfctv=64 CPUTot=72 State=IDLE CfgTRES=cpu=64,gres/gpu=4 AllocTRES=cpu=0,gres/gpu=0",
	}, "\n")

	got, err := parseAvailableResources(raw)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	want := AvailableResources{CPU: 112, GPU: 7, SchedulableNodes: 3, TotalNodes: 6}
	if got != want {
		t.Fatalf("available resources=%+v want=%+v", got, want)
	}
}

func TestParseAvailableResourcesClampsOverAllocation(t *testing.T) {
	got, err := parseAvailableResources("NodeName=over CPUAlloc=12 CPUTot=8 State=MIXED CfgTRES=cpu=8,gres/gpu=2 AllocTRES=cpu=12,gres/gpu=3")
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if got.CPU != 0 || got.GPU != 0 {
		t.Fatalf("expected over-allocation to clamp at zero, got %+v", got)
	}
}

func TestParseAvailableResourcesRejectsMissingRequiredFields(t *testing.T) {
	for _, raw := range []string{
		"CPUAlloc=0 CPUTot=8 State=IDLE",
		"NodeName=node-a CPUAlloc=0 CPUTot=8",
		"NodeName=node-a CPUTot=8 State=IDLE",
	} {
		if _, err := parseAvailableResources(raw); err == nil {
			t.Fatalf("expected malformed node row error for %q", raw)
		}
	}
}

func TestNodeIsSchedulable(t *testing.T) {
	for state, want := range map[string]bool{
		"IDLE":                    true,
		"IDLE+CLOUD":              true,
		"MIXED+CLOUD":             true,
		"MIXED+DYNAMIC":           true,
		"MIXED+DYNAMIC_NORM":      true,
		"MIXED+DYNAMIC+CLOUD":     true,
		"ALLOCATED":               false,
		"IDLE*":                   false,
		"MIXED*":                  false,
		"IDLE~":                   false,
		"IDLE#":                   false,
		"IDLE!":                   false,
		"IDLE%":                   false,
		"IDLE$":                   false,
		"IDLE@":                   false,
		"IDLE^":                   false,
		"IDLE-":                   false,
		"IDLE+DRAIN":              false,
		"MIXED+RESERVED":          false,
		"IDLE+POWERED_DOWN":       false,
		"IDLE+CLOUD+POWERED_DOWN": false,
		"UNKNOWN":                 false,
	} {
		if got := nodeIsSchedulable(state); got != want {
			t.Fatalf("nodeIsSchedulable(%q)=%t want=%t", state, got, want)
		}
	}
}

func TestParseQueueLines(t *testing.T) {
	raw := "" +
		"1001|RUNNING|alice|gpu|8|20G|cpu=8,mem=20G,gres/gpu=1|None\n" +
		"1002|PENDING|alice|cpu|4|10G|N/A|Priority\n" +
		"1003|COMPLETING|bob|gpu|2|5000M|cpu=2,mem=5000M,gres/gpu=2|None\n" +
		"1004|PENDING|carol|cpu|1|4G|N/A|Resources\n"
	data, err := parseQueueLines(raw, nil)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	queue, users := data.Queue, data.Users
	if queue.RunningCPUJobs != 0 || queue.RunningGPUJobs != 2 {
		t.Fatalf("unexpected queue running cpu/gpu job split: %d/%d", queue.RunningCPUJobs, queue.RunningGPUJobs)
	}
	if queue.PendingCPUJobs != 2 || queue.PendingGPUJobs != 0 {
		t.Fatalf("unexpected queue pending cpu/gpu job split: %d/%d", queue.PendingCPUJobs, queue.PendingGPUJobs)
	}
	if len(users) != 3 {
		t.Fatalf("expected 3 users, got %d", len(users))
	}
	userMap := make(map[string]UserSummary, len(users))
	for _, u := range users {
		userMap[u.User] = u
	}
	alice, ok := userMap["alice"]
	if !ok {
		t.Fatalf("expected alice user summary")
	}
	if alice.RunningCPU != 8 || alice.RunningGPU != 1 {
		t.Fatalf("unexpected alice running cpu/gpu totals: %d/%d", alice.RunningCPU, alice.RunningGPU)
	}
	if alice.PendingCPU != 4 || alice.PendingMemMB != 10240 || alice.PendingGPU != 0 {
		t.Fatalf("unexpected alice pending demand cpu/mem/gpu: %d/%d/%d", alice.PendingCPU, alice.PendingMemMB, alice.PendingGPU)
	}
	if alice.RunningCPUJobs != 0 || alice.RunningGPUJobs != 1 {
		t.Fatalf("unexpected alice running cpu/gpu job split: %d/%d", alice.RunningCPUJobs, alice.RunningGPUJobs)
	}
	if alice.PendingCPUJobs != 1 || alice.PendingGPUJobs != 0 {
		t.Fatalf("unexpected alice pending cpu/gpu job split: %d/%d", alice.PendingCPUJobs, alice.PendingGPUJobs)
	}
	carol, ok := userMap["carol"]
	if !ok {
		t.Fatalf("expected carol user summary")
	}
	if carol.PendingCPU != 1 || carol.PendingMemMB != 4096 || carol.PendingGPU != 0 {
		t.Fatalf("unexpected carol pending demand cpu/mem/gpu: %d/%d/%d", carol.PendingCPU, carol.PendingMemMB, carol.PendingGPU)
	}
	if carol.PendingCPUJobs != 1 || carol.PendingGPUJobs != 0 {
		t.Fatalf("unexpected carol pending cpu/gpu job split: %d/%d", carol.PendingCPUJobs, carol.PendingGPUJobs)
	}
	if queue.TotalJobs() != 4 {
		t.Fatalf("unexpected total jobs: %d", queue.TotalJobs())
	}
	if queue.ResourceLoad.RunningGPU != 3 {
		t.Fatalf("unexpected running gpu total: %d", queue.ResourceLoad.RunningGPU)
	}
}

func TestParseQueueLinesRejectsMalformedRow(t *testing.T) {
	_, err := parseQueueLines("1001|RUNNING|alice", nil)
	if err == nil {
		t.Fatal("expected malformed queue row error")
	}
	if !strings.Contains(err.Error(), "expected 8 fields, got 3") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestParseQueueLinesAcceptsTrailingDelimiter(t *testing.T) {
	data, err := parseQueueLines("1001|RUNNING|alice|gpu|8|20G|cpu=8,mem=20G,gres/gpu=1|None|", nil)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	queue := data.Queue
	if queue.RunningGPUJobs != 1 || queue.ResourceLoad.RunningGPU != 1 {
		t.Fatalf("unexpected GPU queue totals: jobs=%d resources=%d", queue.RunningGPUJobs, queue.ResourceLoad.RunningGPU)
	}
}

func TestParseQueueLinesBuildsPartitionAndGroupedJobSummaries(t *testing.T) {
	raw := "" +
		"3001_1|PENDING|alice|gpu|4|16G|cpu=4,mem=16G,gres/gpu=1|Resources\n" +
		"3001_2|PENDING|alice|gpu|4|16G|cpu=4,mem=16G,gres/gpu=1|Resources\n" +
		"3002|RUNNING|bob|cpu|8|32G|cpu=8,mem=32G|None\n"

	data, err := parseQueueLines(raw, nil)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if len(data.Partitions) != 2 {
		t.Fatalf("expected two partitions, got %d", len(data.Partitions))
	}
	partitionByName := make(map[string]PartitionSummary, len(data.Partitions))
	for _, partition := range data.Partitions {
		partitionByName[partition.Name] = partition
	}
	if got := partitionByName["gpu"].Queue.PendingGPUJobs; got != 2 {
		t.Fatalf("expected two task-granular pending GPU jobs, got %d", got)
	}
	if got := partitionByName["gpu"].Queue.ResourceLoad.PendingGPU; got != 2 {
		t.Fatalf("expected two pending GPUs in partition total, got %d", got)
	}
	if got := partitionByName["cpu"].Queue.RunningCPUJobs; got != 1 {
		t.Fatalf("expected one running CPU job, got %d", got)
	}

	if len(data.Jobs) != 2 {
		t.Fatalf("expected two grouped root jobs, got %d", len(data.Jobs))
	}
	jobsByID := make(map[string]JobSummary, len(data.Jobs))
	for _, job := range data.Jobs {
		jobsByID[job.JobID] = job
	}
	arrayJob := jobsByID["3001"]
	if arrayJob.Tasks != 2 || arrayJob.CPU != 8 || arrayJob.GPU != 2 {
		t.Fatalf("unexpected grouped array totals: %+v", arrayJob)
	}
	if arrayJob.User != "alice" || arrayJob.Partition != "gpu" || arrayJob.State != "PENDING" {
		t.Fatalf("unexpected grouped array identity: %+v", arrayJob)
	}
}

func TestParseQueueLinesKeepsDifferentArrayTaskStatesSeparate(t *testing.T) {
	raw := "" +
		"4001_1|RUNNING|alice|gpu|4|16G|cpu=4,mem=16G,gres/gpu=1|None\n" +
		"4001_2|PENDING|alice|gpu|4|16G|cpu=4,mem=16G,gres/gpu=1|Resources\n"

	data, err := parseQueueLines(raw, nil)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if len(data.Jobs) != 2 {
		t.Fatalf("expected separate running and pending groups, got %d", len(data.Jobs))
	}
	states := make(map[string]int, len(data.Jobs))
	for _, job := range data.Jobs {
		if job.JobID != "4001" || job.Tasks != 1 {
			t.Fatalf("unexpected mixed-state group: %+v", job)
		}
		states[job.State]++
	}
	if states["RUNNING"] != 1 || states["PENDING"] != 1 {
		t.Fatalf("unexpected mixed-state groups: %v", states)
	}
}

func TestParseMemRequestMB(t *testing.T) {
	if got := parseMemRequestMB("20G", 1); got != 20480 {
		t.Fatalf("unexpected mem request: %d", got)
	}
	if got := parseMemRequestMB("245090M", 1); got != 245090 {
		t.Fatalf("unexpected mem request: %d", got)
	}
	if got := parseMemRequestMB("500Mc", 4); got != 2000 {
		t.Fatalf("unexpected per-cpu mem request: %d", got)
	}
	if got := parseMemRequestMB("500Mn", 4); got != 500 {
		t.Fatalf("unexpected per-node mem request: %d", got)
	}
}

func TestParseGPUCount(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want int
	}{
		{name: "generic gres", raw: "gres/gpu:2", want: 2},
		{name: "typed gres", raw: "gres/gpu:a100:4,gres/gpu:h100:1", want: 5},
		{name: "numeric typed gres", raw: "gres/gpu:5090:4", want: 4},
		{name: "generic tres", raw: "cpu=8,mem=32G,gres/gpu=2", want: 2},
		{name: "typed tres", raw: "gres/gpu:a100=4,gres/gpu:h100=1", want: 5},
		{name: "numeric typed tres", raw: "gres/gpu:5090=4", want: 4},
		{name: "generic total takes precedence over typed breakdown", raw: "gres/gpu=5,gres/gpu:a100=4,gres/gpu:h100=1", want: 5},
		{name: "gpu accounting metrics are excluded", raw: "gres/gpumem=4096M,gres/gpuutil=100", want: 0},
		{name: "allocation suffix", raw: "gres/gpu:2(IDX:0-1)", want: 2},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := parseGPUCount(tt.raw); got != tt.want {
				t.Fatalf("parseGPUCount(%q)=%d want=%d", tt.raw, got, tt.want)
			}
		})
	}
}

func TestPendingGPUJobsClassifiedByGPURequest(t *testing.T) {
	raw := "" +
		"2001|PENDING|alice|gpu|8|20G|cpu=8,mem=20G,gres/gpu=2|Resources\n" +
		"2002|PENDING|alice|cpu|4|10G|N/A|Priority\n"
	data, err := parseQueueLines(raw, nil)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	users := data.Users
	if len(users) != 1 {
		t.Fatalf("expected one user, got %d", len(users))
	}
	u := users[0]
	if u.PendingJobs() != 2 {
		t.Fatalf("expected 2 pending, got %d", u.PendingJobs())
	}
	if u.RunningCPUJobs != 0 || u.RunningGPUJobs != 0 {
		t.Fatalf("expected no running jobs, got cpu/gpu %d/%d", u.RunningCPUJobs, u.RunningGPUJobs)
	}
	if u.PendingCPUJobs != 1 || u.PendingGPUJobs != 1 {
		t.Fatalf("expected cpu/gpu pending split 1/1, got %d/%d", u.PendingCPUJobs, u.PendingGPUJobs)
	}
}

func TestPendingGPUJobsFallbackByRootJobMap(t *testing.T) {
	raw := "" +
		"37820_1|PENDING|alice|gpu|4|64G|N/A|Resources\n" +
		"37820_2|PENDING|alice|gpu|4|64G|N/A|Resources\n" +
		"37821_1|PENDING|alice|cpu|4|64G|N/A|Priority\n"

	data, err := parseQueueLines(raw, map[string]int{"37820": 2})
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	queue, users := data.Queue, data.Users
	if len(users) != 1 {
		t.Fatalf("expected one user, got %d", len(users))
	}
	u := users[0]
	if u.PendingJobs() != 3 {
		t.Fatalf("expected 3 pending jobs, got %d", u.PendingJobs())
	}
	if u.PendingGPUJobs != 2 || u.PendingCPUJobs != 1 {
		t.Fatalf("expected pending gpu/cpu jobs 2/1, got %d/%d", u.PendingGPUJobs, u.PendingCPUJobs)
	}
	if u.PendingGPU != 4 {
		t.Fatalf("expected exact pending gpu demand 4, got %d", u.PendingGPU)
	}
	if queue.ResourceLoad.PendingGPU != 4 {
		t.Fatalf("expected queue pending gpu total 4, got %d", queue.ResourceLoad.PendingGPU)
	}
	reasons := make(map[string]PendingReasonSummary, len(data.PendingReasons))
	for _, reason := range data.PendingReasons {
		reasons[reason.Reason] = reason
	}
	if reasons["Resources"].GPU != 4 {
		t.Fatalf("expected fallback GPU demand in reason summary, got %+v", reasons["Resources"])
	}
}

func TestParseQueueLinesAggregatesPendingReasons(t *testing.T) {
	raw := "" +
		"5001_1|PENDING|alice|gpu|4|16G|cpu=4,gres/gpu=1|Resources\n" +
		"5001_2|PENDING|alice|gpu|4|16G|cpu=4,gres/gpu=1|Resources\n" +
		"5002|PENDING|bob|cpu|8|32G|N/A|Priority\n" +
		"5003|PENDING|bob|cpu|2|8G|N/A|N/A\n" +
		"5004|RUNNING|carol|cpu|16|64G|cpu=16|None\n"

	data, err := parseQueueLines(raw, nil)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	got := make(map[string]PendingReasonSummary, len(data.PendingReasons))
	for _, reason := range data.PendingReasons {
		got[reason.Reason] = reason
	}
	if got["Resources"] != (PendingReasonSummary{Reason: "Resources", Tasks: 2, CPU: 8, GPU: 2}) {
		t.Fatalf("unexpected Resources summary: %+v", got["Resources"])
	}
	if got["Priority"] != (PendingReasonSummary{Reason: "Priority", Tasks: 1, CPU: 8}) {
		t.Fatalf("unexpected Priority summary: %+v", got["Priority"])
	}
	if got["<unknown>"].Tasks != 1 || len(got) != 3 {
		t.Fatalf("unexpected reason summaries: %+v", got)
	}
}

func TestParseQueueLinesKeepsDifferentPendingReasonsSeparate(t *testing.T) {
	raw := "" +
		"6001_1|PENDING|alice|gpu|4|16G|cpu=4,gres/gpu=1|Resources\n" +
		"6001_2|PENDING|alice|gpu|4|16G|cpu=4,gres/gpu=1|Priority\n"

	data, err := parseQueueLines(raw, nil)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if len(data.Jobs) != 2 {
		t.Fatalf("expected two pending-reason groups, got %d", len(data.Jobs))
	}
}

func TestQueueStripsTerminalControls(t *testing.T) {
	data, err := parseQueueLines("1|PENDING|\x1b]0;title\aalice|\x1b[31mcpu\x1b[0m|1|4G|cpu=1|Prio\x07rity", nil)
	if err != nil {
		t.Fatal(err)
	}
	if data.Users[0].User != "alice" || data.Partitions[0].Name != "cpu" || data.Jobs[0].Reason != "Priority" {
		t.Fatalf("unsafe parsed fields: %+v", data)
	}
}

func TestParseAvailableResourcesIgnoresReasonAndCommentKeyOverwrites(t *testing.T) {
	raw := strings.Join([]string{
		"NodeName=drained-1 CPUAlloc=0 CPUEfctv=64 CPUTot=64 State=IDLE+DRAIN CfgTRES=cpu=64,gres/gpu=4 AllocTRES= Reason=NHC: stuck in State=IDLE CPUAlloc=0 Comment=State=IDLE",
		"NodeName=idle-1 CPUAlloc=0 CPUEfctv=32 CPUTot=32 State=IDLE CfgTRES=cpu=32,gres/gpu=2 AllocTRES= Reason=AllocTRES=cpu=32,gres/gpu=2",
	}, "\n")

	got, err := parseAvailableResources(raw)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	want := AvailableResources{CPU: 32, GPU: 2, SchedulableNodes: 1, TotalNodes: 2}
	if got != want {
		t.Fatalf("available resources=%+v want=%+v", got, want)
	}
}

func TestParseAvailableResourcesHandlesNoNodesInSystem(t *testing.T) {
	for _, raw := range []string{
		"No nodes in the system",
		"  No nodes in the system\n",
		"",
	} {
		got, err := parseAvailableResources(raw)
		if err != nil {
			t.Fatalf("parseAvailableResources(%q) unexpected error: %v", raw, err)
		}
		if got != (AvailableResources{}) {
			t.Fatalf("parseAvailableResources(%q)=%+v want zero", raw, got)
		}
	}
}

func TestParseAvailableResourcesCountsCloudNodesAndMIGGres(t *testing.T) {
	raw := strings.Join([]string{
		"NodeName=cloud-up CPUAlloc=8 CPUEfctv=32 State=MIXED+CLOUD Gres=gpu:a100:1g.5gb:7 GresUsed=gpu:a100:1g.5gb:2(IDX:0-1)",
		"NodeName=cloud-idle CPUAlloc=0 CPUEfctv=16 State=IDLE+CLOUD Gres=gpu:a100:2 GresUsed=gpu:a100:0(IDX:N/A)",
		"NodeName=cloud-down CPUAlloc=0 CPUEfctv=32 State=IDLE+CLOUD+POWERED_DOWN Gres=gpu:a100:4 GresUsed=gpu:a100:0",
	}, "\n")

	got, err := parseAvailableResources(raw)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	want := AvailableResources{CPU: 40, GPU: 7, SchedulableNodes: 2, TotalNodes: 3}
	if got != want {
		t.Fatalf("available resources=%+v want=%+v", got, want)
	}
}

func TestParseGPUCountMIGAndEdgeCases(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want int
	}{
		{name: "mig gres", raw: "gpu:a100:1g.5gb:7", want: 7},
		{name: "mig gres used with idx", raw: "gpu:a100:1g.5gb:2(IDX:0-1)", want: 2},
		{name: "mig gres with socket suffix", raw: "gpu:a100:1g.5gb:7(S:0)", want: 7},
		{name: "mig tres", raw: "gres/gpu:a100:1g.5gb=7", want: 7},
		{name: "multiple mig profiles", raw: "gpu:a100:1g.5gb:3(IDX:0-2),gpu:a100:2g.10gb:2(IDX:3,4)", want: 5},
		{name: "mig missing count rejected", raw: "gpu:a100:1g.5gb", want: 0},
		{name: "generic overrides typed mig", raw: "gres/gpu=4,gres/gpu:a100:1g.5gb=7", want: 4},
		{name: "gpumem excluded", raw: "gres/gpumem:4096,gres/gpuutil:80", want: 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := parseGPUCount(tt.raw); got != tt.want {
				t.Fatalf("parseGPUCount(%q)=%d want=%d", tt.raw, got, tt.want)
			}
		})
	}
}

func TestParseMemRequestMBFractionalPetabyteAndNegative(t *testing.T) {
	tests := []struct {
		raw  string
		cpus int
		want int
	}{
		{raw: "1.5G", cpus: 1, want: 1536},
		{raw: "0.5G", cpus: 1, want: 512},
		{raw: "1.5Gc", cpus: 4, want: 6144},
		{raw: "2.5T", cpus: 1, want: 2621440},
		{raw: "1P", cpus: 1, want: 1073741824},
		{raw: "1p", cpus: 1, want: 1073741824},
		{raw: "-10G", cpus: 1, want: 0},
		{raw: "-500Mc", cpus: 4, want: 0},
		{raw: "N/A", cpus: 4, want: 0},
	}
	for _, tt := range tests {
		if got := parseMemRequestMB(tt.raw, tt.cpus); got != tt.want {
			t.Fatalf("parseMemRequestMB(%q, %d)=%d want=%d", tt.raw, tt.cpus, got, tt.want)
		}
	}
}

func TestParseQueueLinesSkipsOtherOnlyUserAndPartitionSummariesAndClampsNegativeCPU(t *testing.T) {
	raw := strings.Join([]string{
		"1001|SUSPENDED|only_suspended|other_part|8|16G|cpu=8|None",
		"1002|PREEMPTED|only_preempted|other_part|4|8G|cpu=4|None",
		"1003|NODE_FAIL|only_nodefail|other_part|4|8G|cpu=4|None",
		"1004|FAILED|only_failed|other_part|4|8G|cpu=4|None",
		"1005|CANCELLED|only_cancelled|other_part|4|8G|cpu=4|None",
		"1006|PENDING|active_user|active_part|-4|-10G|N/A|Priority",
		"1007|SUSPENDED|active_user|active_part|2|4G|cpu=2|None",
	}, "\n")

	data, err := parseQueueLines(raw, nil)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if data.Queue.Other != 6 {
		t.Fatalf("expected 6 other jobs in queue summary, got %d", data.Queue.Other)
	}
	if len(data.Users) != 1 || data.Users[0].User != "active_user" {
		t.Fatalf("expected only active_user in user summaries, got %+v", data.Users)
	}
	if data.Users[0].PendingCPU != 0 || data.Users[0].PendingMemMB != 0 {
		t.Fatalf("expected negative cpu/mem clamped to 0, got %+v", data.Users[0])
	}
	if len(data.Partitions) != 1 || data.Partitions[0].Name != "active_part" {
		t.Fatalf("expected only active_part in partition summaries, got %+v", data.Partitions)
	}
	if data.Partitions[0].Queue.Other != 1 {
		t.Fatalf("expected active_part to retain its other count, got %+v", data.Partitions[0])
	}
}

func TestRootJobIDAndNumericValidation(t *testing.T) {
	if got := rootJobID("12345 _1"); got != "12345" {
		t.Fatalf("rootJobID with space before underscore=%q want 12345", got)
	}
	if got := rootJobID("12345 .batch"); got != "12345" {
		t.Fatalf("rootJobID with space before dot=%q want 12345", got)
	}
	if isNumericJobID("12345 ") || isNumericJobID(" 12345") {
		t.Fatalf("expected isNumericJobID to reject whitespace")
	}
	if !isNumericJobID("12345") {
		t.Fatalf("expected isNumericJobID to accept digits")
	}

	tests := []struct {
		raw       string
		wantRoot  string
		wantValid bool
	}{
		{raw: "12345", wantRoot: "12345", wantValid: true},
		{raw: "12345_3", wantRoot: "12345", wantValid: true},
		{raw: "12345_[1-4]", wantRoot: "12345", wantValid: true},
		{raw: "12345+0", wantRoot: "12345+0", wantValid: true},
		{raw: "12345+1.batch", wantRoot: "12345+1", wantValid: true},
		{raw: "12345_3+0", wantRoot: "12345+0", wantValid: true},
		{raw: "12345_3+1", wantRoot: "12345+1", wantValid: true},
		{raw: "12345_[1-4]+1", wantRoot: "12345+1", wantValid: true},
		{raw: "12345_3+1.batch", wantRoot: "12345+1", wantValid: true},
		{raw: "12345+0_3", wantRoot: "12345+0_3", wantValid: false},
		{raw: "12345_3+abc", wantRoot: "12345+abc", wantValid: false},
		{raw: "12345_3+", wantRoot: "12345+", wantValid: false},
		{raw: "12345_3+1+2", wantRoot: "12345+1+2", wantValid: false},
		{raw: "12345_3+1_2", wantRoot: "12345+1_2", wantValid: false},
	}
	for _, tt := range tests {
		got := rootJobID(tt.raw)
		if got != tt.wantRoot {
			t.Fatalf("rootJobID(%q)=%q want=%q", tt.raw, got, tt.wantRoot)
		}
		if valid := isValidJobRootID(got); valid != tt.wantValid {
			t.Fatalf("isValidJobRootID(rootJobID(%q))=%t (root=%q) want=%t", tt.raw, valid, got, tt.wantValid)
		}
	}
}

func TestHetJobArrayKeepsSeparateProbeRootsAndJobGroups(t *testing.T) {
	raw := strings.Join([]string{
		"12345_3+0|PENDING|alice|gpu|4|16G|N/A|Resources",
		"12345_4+0|PENDING|alice|gpu|4|16G|N/A|Resources",
		"12345_3+1|PENDING|alice|gpu|4|16G|N/A|Resources",
		"12345_4+1|PENDING|alice|gpu|4|16G|N/A|Resources",
	}, "\n")

	roots := extractPendingJobRoots(raw)
	if len(roots) != 2 || roots[0] != "12345+0" || roots[1] != "12345+1" {
		t.Fatalf("expected separate pending probe roots [12345+0 12345+1], got %v", roots)
	}

	data, err := parseQueueLines(raw, map[string]int{
		"12345+0": 2,
		"12345+1": 0,
	})
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if data.Queue.PendingGPUJobs != 2 || data.Queue.PendingCPUJobs != 2 || data.Queue.ResourceLoad.PendingGPU != 4 {
		t.Fatalf("unexpected het job-array queue totals: %+v", data.Queue)
	}
	if len(data.Jobs) != 2 {
		t.Fatalf("expected 2 separate grouped jobs for het components, got %d (%+v)", len(data.Jobs), data.Jobs)
	}
	jobsByID := make(map[string]JobSummary, len(data.Jobs))
	for _, job := range data.Jobs {
		jobsByID[job.JobID] = job
	}
	comp0, ok0 := jobsByID["12345+0"]
	comp1, ok1 := jobsByID["12345+1"]
	if !ok0 || !ok1 {
		t.Fatalf("expected job groups 12345+0 and 12345+1, got %+v", jobsByID)
	}
	if comp0.Tasks != 2 || comp0.CPU != 8 || comp0.GPU != 4 {
		t.Fatalf("unexpected 12345+0 group totals: %+v", comp0)
	}
	if comp1.Tasks != 2 || comp1.CPU != 8 || comp1.GPU != 0 {
		t.Fatalf("unexpected 12345+1 group totals: %+v", comp1)
	}
}

func BenchmarkParseQueueLines10k(b *testing.B) {
	var sb strings.Builder
	for i := range 10000 {
		if i%2 == 0 {
			fmt.Fprintf(&sb, "%d_%d|RUNNING|user%d|gpu|8|32G|cpu=8,mem=32G,gres/gpu:a100:1g.5gb=2|None\n", 100000+i/10, i%10, i%50)
		} else {
			fmt.Fprintf(&sb, "%d_%d|PENDING|user%d|cpu|4|1.5Gc|N/A|Priority\n", 200000+i/10, i%10, i%50)
		}
	}
	raw := sb.String()
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if _, err := parseQueueLines(raw, nil); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkParseAvailableResources1k(b *testing.B) {
	var sb strings.Builder
	for i := range 1000 {
		fmt.Fprintf(&sb, "NodeName=node-%04d Arch=x86_64 CoresPerSocket=32 CPUAlloc=%d CPUEfctv=64 CPUTot=64 State=MIXED+CLOUD Gres=gpu:a100:1g.5gb:7 GresUsed=gpu:a100:1g.5gb:2(IDX:0-1) CfgTRES=cpu=64,mem=256G AllocTRES=cpu=%d Partitions=gpu Reason=none\n", i, i%64, i%64)
	}
	raw := sb.String()
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if _, err := parseAvailableResources(raw); err != nil {
			b.Fatal(err)
		}
	}
}
