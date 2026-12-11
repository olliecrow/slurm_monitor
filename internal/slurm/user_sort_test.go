package slurm

import "testing"

func TestSortUsersForDisplay(t *testing.T) {
	users := []UserSummary{
		{User: "alice", RunningGPU: 11, RunningCPU: 60, RunningCPUJobs: 5, RunningGPUJobs: 9, PendingCPUJobs: 2, PendingGPUJobs: 1, PendingCPU: 128, PendingGPU: 2, PendingMemMB: 64000},
		{User: "bob", RunningGPU: 0, RunningCPU: 65, RunningCPUJobs: 1, PendingCPUJobs: 1, PendingCPU: 256, PendingMemMB: 128000},
		{User: "carol", RunningGPU: 8, RunningCPU: 32, RunningCPUJobs: 1, RunningGPUJobs: 1, PendingCPUJobs: 1, PendingGPUJobs: 1, PendingCPU: 64, PendingGPU: 1, PendingMemMB: 32000},
		{User: "dave", PendingCPUJobs: 10, PendingCPU: 400},
	}

	SortUsersForDisplay(users)
	if users[0].User != "alice" {
		t.Fatalf("expected alice first by running GPU allocation, got %s", users[0].User)
	}
	if users[1].User != "carol" {
		t.Fatalf("expected carol second by running GPU allocation, got %s", users[1].User)
	}
	if users[2].User != "bob" {
		t.Fatalf("expected bob ahead of a pending-only user by running CPU allocation, got %s", users[2].User)
	}
}

func TestSortUsersForDisplayTieBreakers(t *testing.T) {
	users := []UserSummary{
		{User: "z-mem", RunningGPU: 2, RunningCPU: 8, RunningCPUJobs: 1, PendingGPU: 1, PendingCPU: 4, PendingGPUJobs: 1, PendingCPUJobs: 1, PendingMemMB: 100},
		{User: "a-mem", RunningGPU: 2, RunningCPU: 8, RunningCPUJobs: 1, PendingGPU: 1, PendingCPU: 4, PendingGPUJobs: 1, PendingCPUJobs: 1, PendingMemMB: 100},
		{User: "more-mem", RunningGPU: 2, RunningCPU: 8, RunningCPUJobs: 1, PendingGPU: 1, PendingCPU: 4, PendingGPUJobs: 1, PendingCPUJobs: 1, PendingMemMB: 200},
		{User: "more-pgpu-jobs", RunningGPU: 2, RunningCPU: 8, RunningCPUJobs: 1, PendingGPU: 1, PendingCPU: 4, PendingGPUJobs: 2, PendingCPUJobs: 0, PendingMemMB: 50},
		{User: "more-pjobs", RunningGPU: 2, RunningCPU: 8, RunningCPUJobs: 1, PendingGPU: 1, PendingCPU: 4, PendingGPUJobs: 2, PendingCPUJobs: 1, PendingMemMB: 50},
		{User: "more-pcpu", RunningGPU: 2, RunningCPU: 8, RunningCPUJobs: 1, PendingGPU: 1, PendingCPU: 8},
		{User: "more-pgpu", RunningGPU: 2, RunningCPU: 8, RunningCPUJobs: 1, PendingGPU: 2},
		{User: "more-rjobs", RunningGPU: 2, RunningCPU: 8, RunningCPUJobs: 2, RunningGPUJobs: 1},
	}
	if users[len(users)-1].RunningJobs() != 3 {
		t.Fatalf("unexpected RunningJobs=%d", users[len(users)-1].RunningJobs())
	}
	SortUsersForDisplay(users)
	want := []string{"more-rjobs", "more-pgpu", "more-pcpu", "more-pjobs", "more-pgpu-jobs", "more-mem", "a-mem", "z-mem"}
	for i, w := range want {
		if users[i].User != w {
			t.Fatalf("position %d: got %s want %s", i, users[i].User, w)
		}
	}
}
