package app

import (
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/olliecrow/slurm_monitor/internal/config"
	"github.com/olliecrow/slurm_monitor/internal/slurm"
	"github.com/olliecrow/slurm_monitor/internal/transport"
)

const (
	defaultOnceTextLimit      = 10
	snapshotJSONSchemaVersion = 1
	jobGroupingKey            = "root+user+partition+state+pending_reason"
)

type snapshotJSON struct {
	SchemaVersion      int                    `json:"schema_version"`
	Source             string                 `json:"source"`
	CollectedAt        string                 `json:"collected_at"`
	Filters            *filtersJSON           `json:"filters,omitempty"`
	QueueJobs          queueJobsJSON          `json:"queue_jobs"`
	QueueResources     queueResourcesJSON     `json:"queue_resources"`
	AvailableResources availableResourcesJSON `json:"available_resources"`
	Partitions         partitionListJSON      `json:"partitions"`
	Users              userListJSON           `json:"users"`
	PendingReasons     pendingReasonListJSON  `json:"pending_reasons"`
	Jobs               jobListJSON            `json:"jobs"`
}

type filtersJSON struct {
	Partitions []string `json:"partitions"`
	Users      []string `json:"users"`
}

type queueJobsJSON struct {
	RunningCPU int `json:"running_cpu"`
	RunningGPU int `json:"running_gpu"`
	PendingCPU int `json:"pending_cpu"`
	PendingGPU int `json:"pending_gpu"`
	Other      int `json:"other"`
	Total      int `json:"total"`
}

type queueResourcesJSON struct {
	RunningCPU int `json:"running_cpu"`
	RunningGPU int `json:"running_gpu"`
	PendingCPU int `json:"pending_cpu"`
	PendingGPU int `json:"pending_gpu"`
}

type availableResourcesJSON struct {
	CPU              int `json:"cpu"`
	GPU              int `json:"gpu"`
	SchedulableNodes int `json:"schedulable_nodes"`
	TotalNodes       int `json:"total_nodes"`
}

type partitionListJSON struct {
	Shown int                 `json:"shown"`
	Total int                 `json:"total"`
	Items []partitionItemJSON `json:"items"`
}

type partitionItemJSON struct {
	Name           string `json:"name"`
	RunningCPUJobs int    `json:"running_cpu_jobs"`
	RunningGPUJobs int    `json:"running_gpu_jobs"`
	PendingCPUJobs int    `json:"pending_cpu_jobs"`
	PendingGPUJobs int    `json:"pending_gpu_jobs"`
	Other          int    `json:"other"`
	RunningCPU     int    `json:"running_cpu"`
	RunningGPU     int    `json:"running_gpu"`
	PendingCPU     int    `json:"pending_cpu"`
	PendingGPU     int    `json:"pending_gpu"`
}

type userListJSON struct {
	Shown int            `json:"shown"`
	Total int            `json:"total"`
	Items []userItemJSON `json:"items"`
}

type userItemJSON struct {
	User           string `json:"user"`
	RunningCPU     int    `json:"running_cpu"`
	RunningGPU     int    `json:"running_gpu"`
	RunningCPUJobs int    `json:"running_cpu_jobs"`
	RunningGPUJobs int    `json:"running_gpu_jobs"`
	PendingCPUJobs int    `json:"pending_cpu_jobs"`
	PendingGPUJobs int    `json:"pending_gpu_jobs"`
	PendingCPU     int    `json:"pending_cpu"`
	PendingGPU     int    `json:"pending_gpu"`
	PendingMemMB   int    `json:"pending_mem_mb"`
}

type pendingReasonListJSON struct {
	Shown int                     `json:"shown"`
	Total int                     `json:"total"`
	Items []pendingReasonItemJSON `json:"items"`
}

type pendingReasonItemJSON struct {
	Reason string `json:"reason"`
	Tasks  int    `json:"tasks"`
	CPU    int    `json:"cpu"`
	GPU    int    `json:"gpu"`
}

type jobListJSON struct {
	Shown    int           `json:"shown"`
	Total    int           `json:"total"`
	Grouping string        `json:"grouping"`
	Items    []jobItemJSON `json:"items"`
}

type jobItemJSON struct {
	JobID     string `json:"job_id"`
	User      string `json:"user"`
	Partition string `json:"partition"`
	State     string `json:"state"`
	Reason    string `json:"reason"`
	Tasks     int    `json:"tasks"`
	CPU       int    `json:"cpu"`
	GPU       int    `json:"gpu"`
}

func resolveOnceLimit(cfg config.Config) int {
	if cfg.LimitSet {
		return cfg.Limit
	}
	if cfg.JSON {
		return 0
	}
	return defaultOnceTextLimit
}

func applyLimit[T any](items []T, limit int) []T {
	if limit > 0 && len(items) > limit {
		return items[:limit]
	}
	return items
}

func writeSnapshotText(out io.Writer, source string, snapshot slurm.Snapshot, limit int) {
	if limit < 0 {
		limit = defaultOnceTextLimit
	}

	fmt.Fprintf(out, "source: %s\n", transport.CleanText(source))
	fmt.Fprintf(out, "collected_at: %s\n", snapshot.CollectedAt.Format(time.RFC3339))
	if filterSummary := snapshot.Filter.Summary(); filterSummary != "" {
		fmt.Fprintf(out, "filters: %s\n", filterSummary)
	}
	fmt.Fprintf(
		out,
		"queue_jobs: running_cpu=%d running_gpu=%d pending_cpu=%d pending_gpu=%d other=%d total=%d\n",
		snapshot.Queue.RunningCPUJobs,
		snapshot.Queue.RunningGPUJobs,
		snapshot.Queue.PendingCPUJobs,
		snapshot.Queue.PendingGPUJobs,
		snapshot.Queue.Other,
		snapshot.Queue.TotalJobs(),
	)
	fmt.Fprintf(
		out,
		"queue_resources: running_cpu=%d running_gpu=%d pending_cpu=%d pending_gpu=%d\n",
		snapshot.Queue.ResourceLoad.RunningCPU,
		snapshot.Queue.ResourceLoad.RunningGPU,
		snapshot.Queue.ResourceLoad.PendingCPU,
		snapshot.Queue.ResourceLoad.PendingGPU,
	)
	fmt.Fprintf(
		out,
		"available_resources: cpu=%d gpu=%d schedulable_nodes=%d total_nodes=%d\n",
		snapshot.Available.CPU,
		snapshot.Available.GPU,
		snapshot.Available.SchedulableNodes,
		snapshot.Available.TotalNodes,
	)

	partitions := append([]slurm.PartitionSummary(nil), snapshot.Partitions...)
	slurm.SortPartitionsForDisplay(partitions)
	totalPartitions := len(partitions)
	partitions = applyLimit(partitions, limit)
	fmt.Fprintf(out, "partitions: shown=%d total=%d\n", len(partitions), totalPartitions)
	for _, partition := range partitions {
		q := partition.Queue
		fmt.Fprintf(
			out,
			"  - %s running_cpu_jobs=%d running_gpu_jobs=%d pending_cpu_jobs=%d pending_gpu_jobs=%d other=%d running_cpu=%d running_gpu=%d pending_cpu=%d pending_gpu=%d\n",
			partition.Name,
			q.RunningCPUJobs,
			q.RunningGPUJobs,
			q.PendingCPUJobs,
			q.PendingGPUJobs,
			q.Other,
			q.ResourceLoad.RunningCPU,
			q.ResourceLoad.RunningGPU,
			q.ResourceLoad.PendingCPU,
			q.ResourceLoad.PendingGPU,
		)
	}

	users := append([]slurm.UserSummary(nil), snapshot.Users...)
	slurm.SortUsersForDisplay(users)
	totalUsers := len(users)
	users = applyLimit(users, limit)
	fmt.Fprintf(out, "users: shown=%d total=%d\n", len(users), totalUsers)
	for _, user := range users {
		fmt.Fprintf(
			out,
			"  - %s running_cpu=%d running_gpu=%d running_cpu_jobs=%d running_gpu_jobs=%d pending_cpu_jobs=%d pending_gpu_jobs=%d pending_cpu=%d pending_gpu=%d pending_mem=%s\n",
			user.User,
			user.RunningCPU,
			user.RunningGPU,
			user.RunningCPUJobs,
			user.RunningGPUJobs,
			user.PendingCPUJobs,
			user.PendingGPUJobs,
			user.PendingCPU,
			user.PendingGPU,
			formatMemMB(user.PendingMemMB),
		)
	}

	pendingReasons := append([]slurm.PendingReasonSummary(nil), snapshot.PendingReasons...)
	slurm.SortPendingReasonsForDisplay(pendingReasons)
	totalPendingReasons := len(pendingReasons)
	pendingReasons = applyLimit(pendingReasons, limit)
	fmt.Fprintf(out, "pending_reasons: shown=%d total=%d\n", len(pendingReasons), totalPendingReasons)
	for _, reason := range pendingReasons {
		fmt.Fprintf(
			out,
			"  - reason=%q tasks=%d cpu=%d gpu=%d\n",
			reason.Reason,
			reason.Tasks,
			reason.CPU,
			reason.GPU,
		)
	}

	jobs := append([]slurm.JobSummary(nil), snapshot.Jobs...)
	slurm.SortJobsForDisplay(jobs)
	totalJobs := len(jobs)
	jobs = applyLimit(jobs, limit)
	fmt.Fprintf(out, "jobs: shown=%d total=%d grouping=%s\n", len(jobs), totalJobs, jobGroupingKey)
	for _, job := range jobs {
		fmt.Fprintf(
			out,
			"  - %s user=%s partition=%s state=%s reason=%q tasks=%d cpu=%d gpu=%d\n",
			job.JobID,
			job.User,
			job.Partition,
			job.State,
			job.Reason,
			job.Tasks,
			job.CPU,
			job.GPU,
		)
	}
}

func writeSnapshotJSON(out io.Writer, source string, snapshot slurm.Snapshot, limit int) error {
	if limit < 0 {
		limit = 0
	}

	partitions := append([]slurm.PartitionSummary(nil), snapshot.Partitions...)
	slurm.SortPartitionsForDisplay(partitions)
	totalPartitions := len(partitions)
	partitions = applyLimit(partitions, limit)
	partitionItems := make([]partitionItemJSON, 0, len(partitions))
	for _, partition := range partitions {
		q := partition.Queue
		partitionItems = append(partitionItems, partitionItemJSON{
			Name:           partition.Name,
			RunningCPUJobs: q.RunningCPUJobs,
			RunningGPUJobs: q.RunningGPUJobs,
			PendingCPUJobs: q.PendingCPUJobs,
			PendingGPUJobs: q.PendingGPUJobs,
			Other:          q.Other,
			RunningCPU:     q.ResourceLoad.RunningCPU,
			RunningGPU:     q.ResourceLoad.RunningGPU,
			PendingCPU:     q.ResourceLoad.PendingCPU,
			PendingGPU:     q.ResourceLoad.PendingGPU,
		})
	}

	users := append([]slurm.UserSummary(nil), snapshot.Users...)
	slurm.SortUsersForDisplay(users)
	totalUsers := len(users)
	users = applyLimit(users, limit)
	userItems := make([]userItemJSON, 0, len(users))
	for _, user := range users {
		userItems = append(userItems, userItemJSON{
			User:           user.User,
			RunningCPU:     user.RunningCPU,
			RunningGPU:     user.RunningGPU,
			RunningCPUJobs: user.RunningCPUJobs,
			RunningGPUJobs: user.RunningGPUJobs,
			PendingCPUJobs: user.PendingCPUJobs,
			PendingGPUJobs: user.PendingGPUJobs,
			PendingCPU:     user.PendingCPU,
			PendingGPU:     user.PendingGPU,
			PendingMemMB:   user.PendingMemMB,
		})
	}

	pendingReasons := append([]slurm.PendingReasonSummary(nil), snapshot.PendingReasons...)
	slurm.SortPendingReasonsForDisplay(pendingReasons)
	totalPendingReasons := len(pendingReasons)
	pendingReasons = applyLimit(pendingReasons, limit)
	reasonItems := make([]pendingReasonItemJSON, 0, len(pendingReasons))
	for _, reason := range pendingReasons {
		reasonItems = append(reasonItems, pendingReasonItemJSON{
			Reason: reason.Reason,
			Tasks:  reason.Tasks,
			CPU:    reason.CPU,
			GPU:    reason.GPU,
		})
	}

	jobs := append([]slurm.JobSummary(nil), snapshot.Jobs...)
	slurm.SortJobsForDisplay(jobs)
	totalJobs := len(jobs)
	jobs = applyLimit(jobs, limit)
	jobItems := make([]jobItemJSON, 0, len(jobs))
	for _, job := range jobs {
		jobItems = append(jobItems, jobItemJSON{
			JobID:     job.JobID,
			User:      job.User,
			Partition: job.Partition,
			State:     job.State,
			Reason:    job.Reason,
			Tasks:     job.Tasks,
			CPU:       job.CPU,
			GPU:       job.GPU,
		})
	}

	var filters *filtersJSON
	if !snapshot.Filter.Empty() {
		parts := snapshot.Filter.Partitions
		if parts == nil {
			parts = []string{}
		}
		usrs := snapshot.Filter.Users
		if usrs == nil {
			usrs = []string{}
		}
		filters = &filtersJSON{
			Partitions: parts,
			Users:      usrs,
		}
	}

	payload := snapshotJSON{
		SchemaVersion: snapshotJSONSchemaVersion,
		Source:        transport.CleanText(source),
		CollectedAt:   snapshot.CollectedAt.Format(time.RFC3339),
		Filters:       filters,
		QueueJobs: queueJobsJSON{
			RunningCPU: snapshot.Queue.RunningCPUJobs,
			RunningGPU: snapshot.Queue.RunningGPUJobs,
			PendingCPU: snapshot.Queue.PendingCPUJobs,
			PendingGPU: snapshot.Queue.PendingGPUJobs,
			Other:      snapshot.Queue.Other,
			Total:      snapshot.Queue.TotalJobs(),
		},
		QueueResources: queueResourcesJSON{
			RunningCPU: snapshot.Queue.ResourceLoad.RunningCPU,
			RunningGPU: snapshot.Queue.ResourceLoad.RunningGPU,
			PendingCPU: snapshot.Queue.ResourceLoad.PendingCPU,
			PendingGPU: snapshot.Queue.ResourceLoad.PendingGPU,
		},
		AvailableResources: availableResourcesJSON{
			CPU:              snapshot.Available.CPU,
			GPU:              snapshot.Available.GPU,
			SchedulableNodes: snapshot.Available.SchedulableNodes,
			TotalNodes:       snapshot.Available.TotalNodes,
		},
		Partitions: partitionListJSON{
			Shown: len(partitionItems),
			Total: totalPartitions,
			Items: partitionItems,
		},
		Users: userListJSON{
			Shown: len(userItems),
			Total: totalUsers,
			Items: userItems,
		},
		PendingReasons: pendingReasonListJSON{
			Shown: len(reasonItems),
			Total: totalPendingReasons,
			Items: reasonItems,
		},
		Jobs: jobListJSON{
			Shown:    len(jobItems),
			Total:    totalJobs,
			Grouping: jobGroupingKey,
			Items:    jobItems,
		},
	}

	enc := json.NewEncoder(out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(payload)
}

func formatMemMB(value int) string {
	if value >= 1024*1024 {
		return fmt.Sprintf("%.1fT", float64(value)/1024.0/1024.0)
	}
	if value >= 1024 {
		return fmt.Sprintf("%.1fG", float64(value)/1024.0)
	}
	return fmt.Sprintf("%dM", value)
}
