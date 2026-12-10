package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/olliecrow/slurm_monitor/internal/config"
	"github.com/olliecrow/slurm_monitor/internal/slurm"
	"github.com/olliecrow/slurm_monitor/internal/transport"
	"github.com/olliecrow/slurm_monitor/internal/tui"
)

type fakeTransport struct {
	result transport.RunResult
	err    error
}

func (f fakeTransport) Run(context.Context, string) (transport.RunResult, error) {
	return f.result, f.err
}

func (f fakeTransport) Describe() string {
	return "fake"
}

type scriptedTransport struct {
	calls     int
	responses []transportResponse
}

type transportResponse struct {
	result transport.RunResult
	err    error
}

func (s *scriptedTransport) Run(context.Context, string) (transport.RunResult, error) {
	idx := s.calls
	s.calls++
	if len(s.responses) == 0 {
		return transport.RunResult{}, nil
	}
	if idx >= len(s.responses) {
		idx = len(s.responses) - 1
	}
	r := s.responses[idx]
	return r.result, r.err
}

func (s *scriptedTransport) Describe() string {
	return "scripted"
}

func TestCheckSlurmAvailabilityMissingCommands(t *testing.T) {
	tr := fakeTransport{
		result: transport.RunResult{Stdout: "login banner\n__SLURM_MONITOR_MISSING__ squeue scontrol\n"},
		err:    &transport.RunError{ExitCode: 7, Err: errors.New("exit status 7")},
	}
	err := checkSlurmAvailability(context.Background(), tr, 2*time.Second)
	if err == nil {
		t.Fatalf("expected error")
	}
	var missingErr *missingSlurmCommandsError
	if !errors.As(err, &missingErr) {
		t.Fatalf("expected missingSlurmCommandsError, got %T: %v", err, err)
	}
	if missingErr.missing != "squeue scontrol" {
		t.Fatalf("unexpected missing-command list %q", missingErr.missing)
	}
}

func TestCheckSlurmAvailabilitySanitizesMissingCommands(t *testing.T) {
	tr := fakeTransport{
		result: transport.RunResult{Stdout: "__SLURM_MONITOR_MISSING__ squeue\x1b]0;title\a scontrol\n"},
		err:    &transport.RunError{ExitCode: 7, Err: errors.New("exit status 7")},
	}
	err := checkSlurmAvailability(context.Background(), tr, 2*time.Second)
	var missingErr *missingSlurmCommandsError
	if !errors.As(err, &missingErr) {
		t.Fatalf("expected missingSlurmCommandsError, got %T: %v", err, err)
	}
	if missingErr.missing != "squeue scontrol" {
		t.Fatalf("missing commands %q", missingErr.missing)
	}
	if strings.ContainsAny(missingErr.Error(), "\x1b\x00") {
		t.Fatalf("error retained control text: %q", missingErr.Error())
	}
}

func TestCheckSlurmAvailabilityDoesNotTreatFailureOutputAsMissingCommands(t *testing.T) {
	tr := fakeTransport{
		result: transport.RunResult{Stdout: "remote login banner"},
		err: &transport.RunError{
			Stderr:   "Permission denied (publickey)",
			ExitCode: 255,
			Err:      errors.New("exit status 255"),
		},
	}

	err := checkSlurmAvailability(context.Background(), tr, 2*time.Second)
	if err == nil {
		t.Fatal("expected error")
	}
	var missingErr *missingSlurmCommandsError
	if errors.As(err, &missingErr) {
		t.Fatalf("expected transport failure, got missing-command error: %v", err)
	}
	if strings.Contains(err.Error(), "remote login banner") {
		t.Fatalf("transport error exposed stdout: %v", err)
	}
}

func TestCheckSlurmAvailabilityPasses(t *testing.T) {
	tr := fakeTransport{}
	err := checkSlurmAvailability(context.Background(), tr, 2*time.Second)
	if err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
}

func TestAwaitSlurmAvailabilityRetriesThenPasses(t *testing.T) {
	tr := &scriptedTransport{
		responses: []transportResponse{
			{err: &transport.RunError{Stderr: "Connection timed out", ExitCode: 255, Err: errors.New("exit status 255")}},
			{err: &transport.RunError{Stderr: "Connection timed out", ExitCode: 255, Err: errors.New("exit status 255")}},
			{},
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()

	err := awaitSlurmAvailabilityWithBackoff(ctx, tr, 50*time.Millisecond, 5*time.Millisecond, 10*time.Millisecond)
	if err != nil {
		t.Fatalf("expected eventual success, got %v", err)
	}
	if tr.calls < 3 {
		t.Fatalf("expected at least 3 attempts, got %d", tr.calls)
	}
}

func TestAwaitSlurmAvailabilityStopsOnMissingCommands(t *testing.T) {
	tr := &scriptedTransport{
		responses: []transportResponse{
			{
				result: transport.RunResult{Stdout: "__SLURM_MONITOR_MISSING__ squeue scontrol"},
				err:    &transport.RunError{ExitCode: 7, Err: errors.New("exit status 7")},
			},
			{},
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	err := awaitSlurmAvailabilityWithBackoff(ctx, tr, 50*time.Millisecond, 5*time.Millisecond, 10*time.Millisecond)
	if err == nil {
		t.Fatalf("expected missing-command error")
	}
	if tr.calls != 1 {
		t.Fatalf("expected no retries for missing commands, got %d calls", tr.calls)
	}
}

func TestIsMissingSlurmCommandError(t *testing.T) {
	if isMissingSlurmCommandError(nil) {
		t.Fatalf("expected false for nil error")
	}
	if isMissingSlurmCommandError(errors.New("missing required Slurm commands on fake: squeue")) {
		t.Fatalf("expected false for plain string error")
	}
	err := &missingSlurmCommandsError{source: "fake", missing: "squeue"}
	if !isMissingSlurmCommandError(err) {
		t.Fatalf("expected true for missingSlurmCommandsError")
	}
}

func TestAwaitSlurmAvailabilityHonorsContextCancellation(t *testing.T) {
	tr := &scriptedTransport{
		responses: []transportResponse{
			{err: &transport.RunError{Stderr: "Connection timed out", ExitCode: 255, Err: errors.New("exit status 255")}},
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()

	err := awaitSlurmAvailabilityWithBackoff(ctx, tr, 20*time.Millisecond, 10*time.Millisecond, 20*time.Millisecond)
	if err == nil {
		t.Fatalf("expected context cancellation error")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected context deadline exceeded, got %v", err)
	}
	if tr.calls < 2 {
		t.Fatalf("expected retries before context cancellation, got %d calls", tr.calls)
	}
}

func TestAwaitSlurmAvailabilityStopsOnPermanentTransportFailure(t *testing.T) {
	tr := &scriptedTransport{
		responses: []transportResponse{
			{err: &transport.RunError{Stderr: "Permission denied (publickey)", ExitCode: 255, Err: errors.New("exit status 255")}},
			{},
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	err := awaitSlurmAvailabilityWithBackoff(ctx, tr, 50*time.Millisecond, 5*time.Millisecond, 10*time.Millisecond)
	if err == nil {
		t.Fatalf("expected permanent failure")
	}
	if tr.calls != 1 {
		t.Fatalf("expected no retries for permanent failure, got %d calls", tr.calls)
	}
}

func TestMonitorDurationExpiryIsCleanOnlyForInteractiveMonitor(t *testing.T) {
	expiredCtx, cancelExpired := context.WithTimeout(context.Background(), 0)
	defer cancelExpired()
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	tests := []struct {
		name string
		cfg  config.Config
		ctx  context.Context
		want bool
	}{
		{name: "interactive duration", cfg: config.Config{Duration: time.Second}, ctx: expiredCtx, want: true},
		{name: "one-shot duration", cfg: config.Config{Duration: time.Second, Once: true}, ctx: expiredCtx, want: false},
		{name: "no configured duration", cfg: config.Config{}, ctx: expiredCtx, want: false},
		{name: "operator cancellation", cfg: config.Config{Duration: time.Second}, ctx: canceledCtx, want: false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := monitorDurationExpired(test.cfg, test.ctx); got != test.want {
				t.Fatalf("monitorDurationExpired()=%t want %t", got, test.want)
			}
		})
	}
}

func TestRunOncePrintsQueueAndUserCPUAndGPUSplit(t *testing.T) {
	raw := strings.Join([]string{
		"Login profile banner",
		"__SLURM_MONITOR_BEGIN__",
		"NodeName=node-a CPUAlloc=24 CPUEfctv=32 CPUTot=32 State=MIXED CfgTRES=cpu=32,gres/gpu=4 AllocTRES=cpu=24,gres/gpu=1",
		"__SLURM_MONITOR_SPLIT__",
		"1001|RUNNING|alice|gpu|8|20G|cpu=8,mem=20G,gres/gpu=1|None",
		"1002|PENDING|alice|cpu|4|10G|cpu=4,mem=10G|Priority",
	}, "\n")
	collector := slurm.NewCollector(fakeTransport{
		result: transport.RunResult{Stdout: raw},
	}, 2*time.Second)

	var buf bytes.Buffer
	if err := runOnce(context.Background(), collector, "fake", &buf); err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	out := buf.String()

	if !strings.Contains(out, "queue_jobs: running_cpu=0 running_gpu=1 pending_cpu=1 pending_gpu=0 other=0 total=2") {
		t.Fatalf("expected queue cpu/gpu split in output, got: %q", out)
	}
	if !strings.Contains(out, "queue_resources: running_cpu=8 running_gpu=1 pending_cpu=4 pending_gpu=0") {
		t.Fatalf("expected queue resource totals in output, got: %q", out)
	}
	if !strings.Contains(out, "available_resources: cpu=8 gpu=3 schedulable_nodes=1 total_nodes=1") {
		t.Fatalf("expected available resource totals in output, got: %q", out)
	}
	if !strings.Contains(out, "alice running_cpu=8 running_gpu=1 running_cpu_jobs=0 running_gpu_jobs=1 pending_cpu_jobs=1 pending_gpu_jobs=0 pending_cpu=4 pending_gpu=0") {
		t.Fatalf("expected user resource and cpu/gpu job split in output, got: %q", out)
	}
	if !strings.Contains(out, "gpu running_cpu_jobs=0 running_gpu_jobs=1") || !strings.Contains(out, "cpu running_cpu_jobs=0 running_gpu_jobs=0 pending_cpu_jobs=1") {
		t.Fatalf("expected partition job counts in output, got: %q", out)
	}
	if !strings.Contains(out, `1001 user=alice partition=gpu state=RUNNING reason="" tasks=1 cpu=8 gpu=1`) {
		t.Fatalf("expected grouped job rows in output, got: %q", out)
	}
	if !strings.Contains(out, `pending_reasons: shown=1 total=1`) || !strings.Contains(out, `reason="Priority" tasks=1 cpu=4 gpu=0`) {
		t.Fatalf("expected pending-reason totals in output, got: %q", out)
	}
	if strings.Contains(out, "nodes:") || strings.Contains(out, "totals:") {
		t.Fatalf("did not expect removed node output, got: %q", out)
	}
	if !strings.Contains(out, "partitions: shown=2 total=2") || !strings.Contains(out, "users: shown=1 total=1") || !strings.Contains(out, "jobs: shown=2 total=2 grouping=root+user+partition+state+pending_reason") {
		t.Fatalf("expected shown/total counts and the job grouping key, got: %q", out)
	}
}

type deadlineInspectTransport struct {
	observedRemaining time.Duration
	hasDeadline       bool
	stdout            string
}

func (d *deadlineInspectTransport) Run(ctx context.Context, _ string) (transport.RunResult, error) {
	if deadline, ok := ctx.Deadline(); ok {
		d.hasDeadline = true
		d.observedRemaining = time.Until(deadline)
	}
	return transport.RunResult{Stdout: d.stdout}, nil
}

func (d *deadlineInspectTransport) Describe() string {
	return "deadline-inspector"
}

func TestRunOnceHonorsCommandTimeoutOverTwoMinutes(t *testing.T) {
	raw := strings.Join([]string{
		"__SLURM_MONITOR_BEGIN__",
		"NodeName=node-a CPUAlloc=0 CPUEfctv=8 State=IDLE CfgTRES=cpu=8 AllocTRES=",
		"__SLURM_MONITOR_SPLIT__",
		"1001|RUNNING|alice|cpu|1|4G|cpu=1|None",
	}, "\n")
	tr := &deadlineInspectTransport{stdout: raw}
	collector := slurm.NewCollector(tr, 3*time.Minute)

	var buf bytes.Buffer
	if err := runOnce(context.Background(), collector, "fake", &buf); err != nil {
		t.Fatalf("expected nil error, got %v", err)
	}
	if !tr.hasDeadline {
		t.Fatal("expected collector to set command timeout deadline on context")
	}
	if tr.observedRemaining <= 2*time.Minute {
		t.Fatalf("expected --command-timeout 3m to exceed 2m without hardcoded cap, got %v", tr.observedRemaining)
	}
}

func TestRunOnceFailsFastOnTransientPreflightError(t *testing.T) {
	tr := &scriptedTransport{
		responses: []transportResponse{
			{err: &transport.RunError{Stderr: "Connection timed out", ExitCode: 255, Err: errors.New("exit status 255")}},
			{},
		},
	}

	var stdout, stderr bytes.Buffer
	err := runMonitorWithDeps(config.Config{
		Command:        config.CommandMonitor,
		Mode:           config.ModeRemote,
		Target:         "cluster",
		Once:           true,
		CommandTimeout: time.Second,
		Refresh:        time.Second,
	}, monitorDeps{
		buildTransport: func(config.Config) (transport.Transport, error) { return tr, nil },
		stdout:         &stdout,
		stderr:         &stderr,
	})
	if err == nil {
		t.Fatal("expected --once to fail fast on transient preflight error")
	}
	if tr.calls != 1 {
		t.Fatalf("expected --once preflight to run once without retrying, got %d calls", tr.calls)
	}
}

type blockingShutdownTransport struct {
	collectStarted chan struct{}
	collectExited  atomic.Bool
}

func (b *blockingShutdownTransport) Run(ctx context.Context, command string) (transport.RunResult, error) {
	if strings.Contains(command, "__SLURM_MONITOR_MISSING__") {
		return transport.RunResult{}, nil
	}
	select {
	case b.collectStarted <- struct{}{}:
	default:
	}
	<-ctx.Done()
	time.Sleep(30 * time.Millisecond)
	b.collectExited.Store(true)
	return transport.RunResult{}, ctx.Err()
}

func (b *blockingShutdownTransport) Describe() string {
	return "blocking-shutdown"
}

func TestAppRunWaitsForLoopShutdown(t *testing.T) {
	tr := &blockingShutdownTransport{
		collectStarted: make(chan struct{}, 1),
	}

	var stdout, stderr bytes.Buffer
	err := runMonitorWithDeps(config.Config{
		Command:        config.CommandMonitor,
		Mode:           config.ModeLocal,
		Refresh:        time.Second,
		CommandTimeout: 5 * time.Second,
	}, monitorDeps{
		buildTransport: func(config.Config) (transport.Transport, error) { return tr, nil },
		runTUI: func(tui.Model) error {
			<-tr.collectStarted
			return nil
		},
		stdout: &stdout,
		stderr: &stderr,
	})
	if err != nil {
		t.Fatalf("expected clean exit, got %v", err)
	}
	if !tr.collectExited.Load() {
		t.Fatal("expected runMonitorWithDeps to wait for loop.Run shutdown before returning")
	}
}

func makeLargeSnapshot(count int) slurm.Snapshot {
	snap := slurm.Snapshot{
		CollectedAt: time.Date(2026, 4, 10, 12, 0, 0, 0, time.UTC),
		Queue: slurm.QueueSummary{
			RunningCPUJobs: count,
			PendingGPUJobs: count,
			ResourceLoad: slurm.ResourceTotals{
				RunningCPU: count * 4,
				PendingGPU: count,
			},
		},
		Available: slurm.AvailableResources{
			CPU:              128,
			GPU:              8,
			SchedulableNodes: 4,
			TotalNodes:       4,
		},
	}
	for i := 1; i <= count; i++ {
		snap.Partitions = append(snap.Partitions, slurm.PartitionSummary{
			Name: fmt.Sprintf("part-%02d", i),
			Queue: slurm.QueueSummary{
				RunningCPUJobs: i,
				ResourceLoad:   slurm.ResourceTotals{RunningCPU: i * 4},
			},
		})
		snap.Users = append(snap.Users, slurm.UserSummary{
			User:           fmt.Sprintf("user-%02d", i),
			RunningCPU:     i * 4,
			RunningCPUJobs: i,
			PendingMemMB:   i * 1024,
		})
		snap.PendingReasons = append(snap.PendingReasons, slurm.PendingReasonSummary{
			Reason: fmt.Sprintf("Reason%02d", i),
			Tasks:  i,
			CPU:    i * 2,
		})
		snap.Jobs = append(snap.Jobs, slurm.JobSummary{
			JobID:     fmt.Sprintf("%d", 1000+i),
			User:      fmt.Sprintf("user-%02d", i),
			Partition: fmt.Sprintf("part-%02d", i),
			State:     "RUNNING",
			Tasks:     1,
			CPU:       4,
		})
	}
	return snap
}

func TestWriteSnapshotTextLimits(t *testing.T) {
	snap := makeLargeSnapshot(12)

	var defaultBuf bytes.Buffer
	writeSnapshotText(&defaultBuf, "local", snap, defaultOnceTextLimit)
	if !strings.Contains(defaultBuf.String(), "partitions: shown=10 total=12") ||
		!strings.Contains(defaultBuf.String(), "users: shown=10 total=12") ||
		!strings.Contains(defaultBuf.String(), "pending_reasons: shown=10 total=12") ||
		!strings.Contains(defaultBuf.String(), "jobs: shown=10 total=12 grouping=root+user+partition+state+pending_reason") {
		t.Fatalf("expected default text limit of 10, got:\n%s", defaultBuf.String())
	}

	var unlimitedBuf bytes.Buffer
	writeSnapshotText(&unlimitedBuf, "local", snap, 0)
	if !strings.Contains(unlimitedBuf.String(), "partitions: shown=12 total=12") ||
		!strings.Contains(unlimitedBuf.String(), "jobs: shown=12 total=12") {
		t.Fatalf("expected unlimited text output, got:\n%s", unlimitedBuf.String())
	}

	var customBuf bytes.Buffer
	writeSnapshotText(&customBuf, "local", snap, 3)
	if !strings.Contains(customBuf.String(), "partitions: shown=3 total=12") ||
		!strings.Contains(customBuf.String(), "users: shown=3 total=12") {
		t.Fatalf("expected custom text limit of 3, got:\n%s", customBuf.String())
	}
}

func TestWriteSnapshotJSONStructureAndLimits(t *testing.T) {
	snap := makeLargeSnapshot(12)

	// Unset limit in JSON mode returns all rows with 2-space indent.
	var allBuf bytes.Buffer
	if err := writeSnapshotJSON(&allBuf, "ssh:cluster\x1b[31m", snap, 0); err != nil {
		t.Fatalf("writeSnapshotJSON failed: %v", err)
	}
	rawAll := allBuf.String()
	if !strings.Contains(rawAll, "\n  \"schema_version\": 1,\n") {
		t.Fatalf("expected 2-space indented schema_version=1, got:\n%s", rawAll)
	}
	var decoded snapshotJSON
	if err := json.Unmarshal([]byte(rawAll), &decoded); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if decoded.SchemaVersion != 1 || decoded.Source != "ssh:cluster" {
		t.Fatalf("unexpected metadata: %+v", decoded)
	}
	if decoded.Partitions.Shown != 12 || decoded.Partitions.Total != 12 || len(decoded.Partitions.Items) != 12 {
		t.Fatalf("expected all 12 partitions, got shown=%d total=%d len=%d",
			decoded.Partitions.Shown, decoded.Partitions.Total, len(decoded.Partitions.Items))
	}
	if decoded.Jobs.Grouping != "root+user+partition+state+pending_reason" {
		t.Fatalf("unexpected jobs grouping: %q", decoded.Jobs.Grouping)
	}

	// Explicit limit caps rows and reports shown/total.
	var cappedBuf bytes.Buffer
	if err := writeSnapshotJSON(&cappedBuf, "local", snap, 2); err != nil {
		t.Fatalf("writeSnapshotJSON capped failed: %v", err)
	}
	var capped snapshotJSON
	if err := json.Unmarshal(cappedBuf.Bytes(), &capped); err != nil {
		t.Fatalf("invalid capped JSON: %v", err)
	}
	if capped.Partitions.Shown != 2 || capped.Partitions.Total != 12 || len(capped.Partitions.Items) != 2 ||
		capped.Users.Shown != 2 || capped.Users.Total != 12 ||
		capped.PendingReasons.Shown != 2 || capped.PendingReasons.Total != 12 ||
		capped.Jobs.Shown != 2 || capped.Jobs.Total != 12 {
		t.Fatalf("expected capped shown=2 total=12 across sections, got %+v", capped)
	}

	// Empty snapshot serializes non-nil [] arrays (never null).
	var emptyBuf bytes.Buffer
	if err := writeSnapshotJSON(&emptyBuf, "local", slurm.Snapshot{CollectedAt: snap.CollectedAt}, 0); err != nil {
		t.Fatalf("writeSnapshotJSON empty failed: %v", err)
	}
	if strings.Contains(emptyBuf.String(), ": null") {
		t.Fatalf("expected non-nil empty arrays in JSON, got:\n%s", emptyBuf.String())
	}
}

func TestRunOnceWithConfigJSONModeAndLimitResolution(t *testing.T) {
	raw := strings.Join([]string{
		"__SLURM_MONITOR_BEGIN__",
		"NodeName=node-a CPUAlloc=8 CPUEfctv=32 CPUTot=32 State=MIXED CfgTRES=cpu=32,gres/gpu=4 AllocTRES=cpu=8,gres/gpu=1",
		"__SLURM_MONITOR_SPLIT__",
		"1001|RUNNING|alice|gpu|8|20G|cpu=8,mem=20G,gres/gpu=1|None",
		"1002|PENDING|bob|cpu|4|10G|cpu=4,mem=10G|Priority",
	}, "\n")
	collector := slurm.NewCollector(fakeTransport{result: transport.RunResult{Stdout: raw}}, 2*time.Second)

	var out bytes.Buffer
	cfg := config.Config{Once: true, JSON: true, Limit: 1, LimitSet: true}
	if err := runOnceWithConfig(context.Background(), collector, "fake", cfg, &out); err != nil {
		t.Fatalf("runOnceWithConfig JSON failed: %v", err)
	}
	var decoded snapshotJSON
	if err := json.Unmarshal(out.Bytes(), &decoded); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if decoded.SchemaVersion != 1 || decoded.Users.Shown != 1 || decoded.Users.Total != 2 {
		t.Fatalf("unexpected JSON output: %+v", decoded)
	}
}

func TestFormatMemMB(t *testing.T) {
	if got := formatMemMB(512); got != "512M" {
		t.Fatalf("formatMemMB(512)=%q", got)
	}
	if got := formatMemMB(2048); got != "2.0G" {
		t.Fatalf("formatMemMB(2048)=%q", got)
	}
	if got := formatMemMB(2 * 1024 * 1024); got != "2.0T" {
		t.Fatalf("formatMemMB(2T)=%q", got)
	}
}

func TestOnceOutputIncludesActiveFilterSummary(t *testing.T) {
	snap := makeLargeSnapshot(2)
	snap.Filter = slurm.ScopeFilter{
		Partitions: []string{"gpu"},
		Users:      []string{"alice"},
	}

	var textBuf bytes.Buffer
	writeSnapshotText(&textBuf, "local", snap, defaultOnceTextLimit)
	if !strings.Contains(textBuf.String(), "filters: partition=gpu user=alice\n") {
		t.Fatalf("expected filters line in text output, got:\n%s", textBuf.String())
	}

	var jsonBuf bytes.Buffer
	if err := writeSnapshotJSON(&jsonBuf, "local", snap, 0); err != nil {
		t.Fatalf("writeSnapshotJSON failed: %v", err)
	}
	var decoded snapshotJSON
	if err := json.Unmarshal(jsonBuf.Bytes(), &decoded); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if decoded.Filters == nil || strings.Join(decoded.Filters.Partitions, ",") != "gpu" || strings.Join(decoded.Filters.Users, ",") != "alice" {
		t.Fatalf("unexpected filters in JSON: %+v", decoded.Filters)
	}

	// Unfiltered snapshot omits filters line/field.
	snap.Filter = slurm.ScopeFilter{}
	textBuf.Reset()
	writeSnapshotText(&textBuf, "local", snap, defaultOnceTextLimit)
	if strings.Contains(textBuf.String(), "filters:") {
		t.Fatalf("unexpected filters line for unfiltered snapshot:\n%s", textBuf.String())
	}
	jsonBuf.Reset()
	if err := writeSnapshotJSON(&jsonBuf, "local", snap, 0); err != nil {
		t.Fatalf("writeSnapshotJSON failed: %v", err)
	}
	if strings.Contains(jsonBuf.String(), `"filters"`) {
		t.Fatalf("unexpected filters key for unfiltered JSON:\n%s", jsonBuf.String())
	}
}

func TestBuildTransportAndRunDispatch(t *testing.T) {
	localTr, err := buildTransport(config.Config{Mode: config.ModeLocal})
	if err != nil || localTr.Describe() != "local" {
		t.Fatalf("expected local transport, got %v err=%v", localTr, err)
	}
	remoteTr, err := buildTransport(config.Config{Mode: config.ModeRemote, Target: "cluster.example.org"})
	if err != nil || !strings.Contains(remoteTr.Describe(), "cluster.example.org") {
		t.Fatalf("expected ssh transport, got %v err=%v", remoteTr, err)
	}
	if _, err := buildTransport(config.Config{Mode: config.Mode("bogus")}); err == nil {
		t.Fatal("expected unsupported mode error")
	}
	if err := Run(config.Config{Command: config.Command("bogus")}); err == nil {
		t.Fatal("expected unsupported command error")
	}
}

func TestCheckSlurmAvailabilityTimeoutAndEmptyMissingMarker(t *testing.T) {
	timeoutTr := fakeTransport{
		err: &transport.RunError{Timeout: true, Err: context.DeadlineExceeded},
	}
	if err := checkSlurmAvailability(context.Background(), timeoutTr, time.Second); err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("expected timeout error message, got %v", err)
	}

	emptyMarkerTr := fakeTransport{
		result: transport.RunResult{Stdout: "no marker"},
		err:    &transport.RunError{ExitCode: 7, Err: errors.New("exit 7")},
	}
	if err := checkSlurmAvailability(context.Background(), emptyMarkerTr, time.Second); err == nil || !strings.Contains(err.Error(), "without a missing-command list") {
		t.Fatalf("expected missing-command-list error, got %v", err)
	}
}

func TestResolveOnceLimitAndDoctorLatencyFormatting(t *testing.T) {
	if got := resolveOnceLimit(config.Config{Once: true}); got != defaultOnceTextLimit {
		t.Fatalf("default text limit=%d", got)
	}
	if got := resolveOnceLimit(config.Config{Once: true, JSON: true}); got != 0 {
		t.Fatalf("default JSON limit=%d", got)
	}
	if got := resolveOnceLimit(config.Config{Once: true, Limit: 0, LimitSet: true}); got != 0 {
		t.Fatalf("explicit 0 limit=%d", got)
	}
	if got := formatDoctorLatency(-time.Second); got != "0s" {
		t.Fatalf("negative latency=%q", got)
	}
	if got := formatDoctorLatency(250 * time.Microsecond); !strings.Contains(got, "µs") && !strings.Contains(got, "us") {
		t.Fatalf("sub-ms latency=%q", got)
	}
	if got := formatDoctorLatency(15 * time.Millisecond); got != "15ms" {
		t.Fatalf("ms latency=%q", got)
	}
}
