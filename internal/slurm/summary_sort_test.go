package slurm

import "testing"

func TestSortPartitionsForDisplayPrioritizesPendingPressure(t *testing.T) {
	partitions := []PartitionSummary{
		{Name: "running-gpu", Queue: QueueSummary{RunningGPUJobs: 20, ResourceLoad: ResourceTotals{RunningGPU: 40}}},
		{Name: "pending-cpu", Queue: QueueSummary{PendingCPUJobs: 100, ResourceLoad: ResourceTotals{PendingCPU: 1000}}},
		{Name: "pending-gpu", Queue: QueueSummary{PendingGPUJobs: 1, ResourceLoad: ResourceTotals{PendingGPU: 1}}},
	}

	SortPartitionsForDisplay(partitions)
	if partitions[0].Name != "pending-gpu" || partitions[1].Name != "pending-cpu" || partitions[2].Name != "running-gpu" {
		t.Fatalf("unexpected partition order: %v", []string{partitions[0].Name, partitions[1].Name, partitions[2].Name})
	}
}

func TestSortPendingReasonsForDisplayPrioritizesResourcePressure(t *testing.T) {
	reasons := []PendingReasonSummary{
		{Reason: "many-tasks", Tasks: 1000, CPU: 1000},
		{Reason: "gpu", Tasks: 1, CPU: 4, GPU: 1},
		{Reason: "cpu", Tasks: 10, CPU: 2000},
	}

	SortPendingReasonsForDisplay(reasons)
	want := []string{"gpu", "cpu", "many-tasks"}
	for i := range want {
		if reasons[i].Reason != want[i] {
			t.Fatalf("unexpected reason order at %d: got %s want %s", i, reasons[i].Reason, want[i])
		}
	}
}

func TestSortJobsForDisplayPrioritizesWorkClassAndSize(t *testing.T) {
	jobs := []JobSummary{
		{JobID: "4", State: "RUNNING", CPU: 500},
		{JobID: "3", State: "PENDING", CPU: 100},
		{JobID: "2", State: "RUNNING", CPU: 10, GPU: 8},
		{JobID: "1", State: "PENDING", CPU: 4, GPU: 1},
		{JobID: "5", State: "PENDING", CPU: 8, GPU: 2},
		{JobID: "0", State: "SUSPENDED", CPU: 1000, GPU: 100},
	}

	SortJobsForDisplay(jobs)
	want := []string{"5", "1", "2", "3", "4", "0"}
	for i := range want {
		if jobs[i].JobID != want[i] {
			t.Fatalf("unexpected job order at %d: got %s want %s", i, jobs[i].JobID, want[i])
		}
	}
}

func TestSortJobsForDisplayUsesReasonAsFinalTieBreaker(t *testing.T) {
	jobs := []JobSummary{
		{JobID: "1", User: "alice", Partition: "gpu", State: "PENDING", Reason: "Resources", CPU: 4},
		{JobID: "1", User: "alice", Partition: "gpu", State: "PENDING", Reason: "Priority", CPU: 4},
	}

	SortJobsForDisplay(jobs)
	if jobs[0].Reason != "Priority" || jobs[1].Reason != "Resources" {
		t.Fatalf("unexpected reason tie-break order: %v", []string{jobs[0].Reason, jobs[1].Reason})
	}
}

func TestSortTieBreakersForPartitionsReasonsAndJobs(t *testing.T) {
	parts := []PartitionSummary{
		{Name: "beta", Queue: QueueSummary{RunningCPUJobs: 1}},
		{Name: "alpha", Queue: QueueSummary{RunningCPUJobs: 1}},
	}
	SortPartitionsForDisplay(parts)
	if parts[0].Name != "alpha" || parts[1].Name != "beta" {
		t.Fatalf("unexpected partition tie-break: %+v", parts)
	}

	reasons := []PendingReasonSummary{
		{Reason: "ZReason", Tasks: 5, CPU: 10, GPU: 1},
		{Reason: "AReason", Tasks: 5, CPU: 10, GPU: 1},
		{Reason: "MoreTasks", Tasks: 6, CPU: 10, GPU: 1},
	}
	SortPendingReasonsForDisplay(reasons)
	if reasons[0].Reason != "MoreTasks" || reasons[1].Reason != "AReason" || reasons[2].Reason != "ZReason" {
		t.Fatalf("unexpected reason tie-break: %+v", reasons)
	}

	jobs := []JobSummary{
		{JobID: "10", User: "bob", Partition: "gpu", State: "PENDING", Reason: "Priority", Tasks: 2, CPU: 8, GPU: 1},
		{JobID: "10", User: "alice", Partition: "gpu", State: "PENDING", Reason: "Priority", Tasks: 2, CPU: 8, GPU: 1},
		{JobID: "10", User: "alice", Partition: "cpu", State: "PENDING", Reason: "Priority", Tasks: 2, CPU: 8, GPU: 1},
		{JobID: "09", User: "carol", Partition: "gpu", State: "PENDING", Reason: "Priority", Tasks: 2, CPU: 8, GPU: 1},
		{JobID: "11", User: "dave", Partition: "gpu", State: "PENDING", Reason: "Priority", Tasks: 3, CPU: 8, GPU: 1},
	}
	SortJobsForDisplay(jobs)
	if jobs[0].JobID != "11" || jobs[1].JobID != "09" || jobs[2].Partition != "cpu" || jobs[3].User != "alice" || jobs[4].User != "bob" {
		t.Fatalf("unexpected job tie-break order: %+v", jobs)
	}
}
