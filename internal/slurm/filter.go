package slurm

import (
	"slices"
	"strings"

	"github.com/olliecrow/slurm_monitor/internal/transport"
)

// ScopeFilter restricts collected Slurm views client-side without altering
// the fixed read-only squeue and scontrol commands.
type ScopeFilter struct {
	Partitions []string
	Users      []string
}

func (f ScopeFilter) Empty() bool {
	return len(f.Partitions) == 0 && len(f.Users) == 0
}

func (f ScopeFilter) Clone() ScopeFilter {
	return ScopeFilter{
		Partitions: slices.Clone(f.Partitions),
		Users:      slices.Clone(f.Users),
	}
}

func (f ScopeFilter) MatchPartition(partition string) bool {
	if len(f.Partitions) == 0 {
		return true
	}
	return slices.Contains(f.Partitions, partition)
}

func (f ScopeFilter) MatchUser(user string) bool {
	if len(f.Users) == 0 {
		return true
	}
	return slices.Contains(f.Users, user)
}

func (f ScopeFilter) MatchQueueRow(partition, user string) bool {
	return f.MatchPartition(partition) && f.MatchUser(user)
}

// MatchNodePartitions reports whether a node's Partitions= comma-separated
// field matches the active partition filter, ignoring Slurm's trailing '*'
// default-partition marker. When no partition filter is active, all nodes match.
func (f ScopeFilter) MatchNodePartitions(rawPartitions string) bool {
	if len(f.Partitions) == 0 {
		return true
	}
	for token := range strings.SplitSeq(rawPartitions, ",") {
		name := strings.TrimSpace(transport.CleanText(token))
		name = strings.TrimSuffix(name, "*")
		if name != "" && slices.Contains(f.Partitions, name) {
			return true
		}
	}
	return false
}

// Summary formats active filters for display in dry-run, --once, and TUI headers.
func (f ScopeFilter) Summary() string {
	var parts []string
	if len(f.Partitions) > 0 {
		cleaned := make([]string, 0, len(f.Partitions))
		for _, p := range f.Partitions {
			if c := strings.TrimSpace(transport.CleanText(p)); c != "" {
				cleaned = append(cleaned, c)
			}
		}
		if len(cleaned) > 0 {
			parts = append(parts, "partition="+strings.Join(cleaned, ","))
		}
	}
	if len(f.Users) > 0 {
		cleaned := make([]string, 0, len(f.Users))
		for _, u := range f.Users {
			if c := strings.TrimSpace(transport.CleanText(u)); c != "" {
				cleaned = append(cleaned, c)
			}
		}
		if len(cleaned) > 0 {
			parts = append(parts, "user="+strings.Join(cleaned, ","))
		}
	}
	return strings.Join(parts, " ")
}
