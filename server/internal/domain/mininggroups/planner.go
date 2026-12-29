// Package mininggroups reconciles Fleet's board pool intent with controller groups.
package mininggroups

import (
	"fmt"
	"slices"

	"github.com/block/proto-fleet/server/internal/domain/poolconfigurations"
)

type StepKind string

const (
	Create    StepKind = "create"
	Remove    StepKind = "remove"
	Configure StepKind = "configure"
	Start     StepKind = "start"
	Stop      StepKind = "stop"
	Transfer  StepKind = "transfer"
	Wait      StepKind = "wait"
	Done      StepKind = "done"
)

// ConfigRevision identifies a Fleet configuration, never a hash of credentials.
// Managed and Configured come from durable Fleet application receipts, not names.
type Group struct {
	resumeAfterClear bool

	Paused         bool     `json:"paused,omitempty"`
	ID             string   `json:"id"`
	Revision       int64    `json:"revision"`
	ConfigRevision string   `json:"config_revision"`
	Inherited      bool     `json:"inherited,omitempty"`
	Managed        bool     `json:"managed"`
	Configured     bool     `json:"configured"`
	Mining         bool     `json:"mining"`
	CustomPolicy   bool     `json:"custom_policy"`
	Members        []string `json:"members"`
}
type Snapshot struct {
	// Shared pool edits and clears have reviewed targets. Rebuild these on
	// each pass from the authorized attempt, never from saved assignments.
	reviewedTargets map[string]string
	Enabled         bool    `json:"enabled"`
	MaxGroups       int     `json:"max_groups"`
	Pending         bool    `json:"pending"`
	Groups          []Group `json:"groups"`
}

// An unsupported assignment requires a new request or an operator policy
// change. Retrying it indefinitely cannot make progress on this snapshot.
type unsupportedAssignmentError struct{ message string }

func (e *unsupportedAssignmentError) Error() string { return e.message }

// Step is persisted before I/O. Its exact request and key are replayed after a
// lost response; a new observation can produce a new step only after resolution.
type Step struct {
	Kind                   StepKind `json:"kind"`
	GroupID                string   `json:"group_id,omitempty"`
	SourceID               string   `json:"source_id,omitempty"`
	ExpectedRevision       int64    `json:"expected_revision,omitempty"`
	SourceExpectedRevision int64    `json:"source_expected_revision,omitempty"`
	ConfigRevision         string   `json:"config_revision,omitempty"`
	MACs                   []string `json:"macs,omitempty"`
}

// Plan returns one minimal next mutation. Unselected members are preserved.
// Equal pool contents never merge independently owned configuration identities.
func Plan(desired map[string]string, observed Snapshot) (Step, error) {
	if !observed.Enabled {
		return Step{}, fmt.Errorf("enable mining groups before setting board pools")
	}
	if observed.Pending {
		return Step{Kind: Wait}, nil
	}
	membership := map[string]Group{}
	groups := slices.Clone(observed.Groups)
	slices.SortFunc(groups, func(a, b Group) int {
		if a.ID < b.ID {
			return -1
		}
		if a.ID > b.ID {
			return 1
		}
		return 0
	})
	for _, g := range groups {
		for _, mac := range g.Members {
			if _, exists := membership[mac]; exists {
				return Step{}, fmt.Errorf("ambiguous board membership")
			}
			membership[mac] = g
		}
	}
	// Proven inherited settings are already satisfied in default. Never make
	// default a destination or change its running state as a side effect of a
	// different board's request. Changed revisions use ordinary managed groups.
	remaining := make(map[string]string, len(desired))
	for mac, key := range desired {
		group := membership[mac]
		if group.ID == "default" && group.Inherited && group.Configured && group.ConfigRevision == key {
			continue
		}
		remaining[mac] = key
	}
	if len(observed.reviewedTargets) > 0 {
		for mac, key := range observed.reviewedTargets {
			// An installed board can join a group without a source group.
			// Clearing requires a known group for runtime verification.
			if mac == "" || key == "" || desired[mac] != key || (poolconfigurations.IsClearedPoolIntent(key) && membership[mac].ID == "") {
				return Step{}, fmt.Errorf("selected board or pool configuration is missing")
			}
		}
		// A tuned group is never a destination for other boards. The controller
		// still counts it against capacity, even when it needs no pool write.
		step, err := planCustomPools(groups, observed.reviewedTargets, remaining)
		if err != nil || step.Kind != "" {
			return step, err
		}
		groups = slices.DeleteFunc(groups, func(g Group) bool { return g.CustomPolicy })
	}
	desired = remaining
	keys := make([]string, 0, len(desired))
	for mac, key := range desired {
		if mac == "" || key == "" {
			return Step{}, fmt.Errorf("board and configuration identity are required")
		}
		if !slices.Contains(keys, key) {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	for _, key := range keys {
		var destination *Group
		for i := range groups {
			g := &groups[i]
			if g.Managed && g.ID != "default" && g.ConfigRevision == key {
				destination = g
				break
			}
		}
		if destination == nil {
			// Reconfigure in place only when every member requests the same revision.
			for i := range groups {
				g := &groups[i]
				if !g.Managed || g.ID == "default" || len(g.Members) == 0 {
					continue
				}
				all := true
				for _, mac := range g.Members {
					if desired[mac] != key {
						all = false
						break
					}
				}
				if all {
					return Step{Kind: Configure, GroupID: g.ID, ExpectedRevision: g.Revision, ConfigRevision: key}, nil
				}
			}
			// Reuse an empty Fleet-owned group whose previous configuration has no
			// remaining intent. Repeated edits must not consume controller capacity.
			for _, g := range groups {
				if g.Managed && g.ID != "default" && !g.CustomPolicy && len(g.Members) == 0 && !slices.Contains(keys, g.ConfigRevision) {
					return Step{Kind: Configure, GroupID: g.ID, ExpectedRevision: g.Revision, ConfigRevision: key}, nil
				}
			}
			for mac, want := range desired {
				if want == key && membership[mac].CustomPolicy {
					return Step{}, &unsupportedAssignmentError{"splitting a group with custom operator policy requires operator policy review"}
				}
			}
			if observed.MaxGroups <= 0 || len(observed.Groups) >= observed.MaxGroups {
				return Step{}, &unsupportedAssignmentError{"mining group capacity reached"}
			}
			return Step{Kind: Create, ConfigRevision: key}, nil
		}
		if !destination.Configured {
			return Step{Kind: Configure, GroupID: destination.ID, ExpectedRevision: destination.Revision, ConfigRevision: key}, nil
		}
		if poolconfigurations.IsClearedPoolIntent(key) && destination.Mining {
			return Step{Kind: Stop, GroupID: destination.ID, ExpectedRevision: destination.Revision, ConfigRevision: key}, nil
		}
		if !poolconfigurations.IsClearedPoolIntent(key) && !destination.Mining && !destination.Paused {
			return Step{Kind: Start, GroupID: destination.ID, ExpectedRevision: destination.Revision, ConfigRevision: key}, nil
		}
		macs := []string{}
		for mac, want := range desired {
			if want == key && membership[mac].ID != destination.ID {
				macs = append(macs, mac)
			}
		}
		slices.Sort(macs)
		if len(macs) == 0 {
			continue
		}
		source := membership[macs[0]]
		if source.CustomPolicy || destination.CustomPolicy {
			return Step{}, &unsupportedAssignmentError{"moving boards with custom operator policy requires operator policy review"}
		}
		selected := []string{}
		for _, mac := range macs {
			if membership[mac].ID == source.ID {
				selected = append(selected, mac)
			}
		}
		return Step{Kind: Transfer, SourceID: source.ID, GroupID: destination.ID, ExpectedRevision: destination.Revision, SourceExpectedRevision: source.Revision, MACs: selected, ConfigRevision: key}, nil
	}
	for _, g := range groups {
		if g.Managed && g.ID != "default" && len(g.Members) == 0 && !g.CustomPolicy && !slices.Contains(keys, g.ConfigRevision) {
			return Step{Kind: Remove, GroupID: g.ID, ExpectedRevision: g.Revision}, nil
		}
	}
	return Step{Kind: Done}, nil
}

// A pool edit must preserve an existing stop. Replacing cleared pools is the
// exception. Keep that intent if the same attempt must replace the pools again.
func resumeAfterPoolChange(previous, next string, pending, paused bool) bool {
	return !paused && !poolconfigurations.IsClearedPoolIntent(next) &&
		(poolconfigurations.IsClearedPoolIntent(previous) || pending)
}

// planCustomPools keeps each tuned group independent, even when several groups
// use the same configuration. Remove its members from ordinary consolidation.
func planCustomPools(groups []Group, targets, remaining map[string]string) (Step, error) {
	tunedTargets := 0
	for _, g := range groups {
		if !g.CustomPolicy {
			continue
		}
		var key string
		selected := 0
		for _, mac := range g.Members {
			delete(remaining, mac)
			want, ok := targets[mac]
			if !ok {
				continue
			}
			if key != "" && key != want {
				return Step{}, &unsupportedAssignmentError{"splitting a group with custom operator policy requires operator policy review"}
			}
			key = want
			selected++
		}
		tunedTargets += selected
		if selected == 0 {
			continue
		}
		matched := g.Managed && g.Configured && g.ConfigRevision == key && (g.ID != "default" || g.Inherited)
		kind := Configure
		if matched {
			switch {
			case poolconfigurations.IsClearedPoolIntent(key) && g.Mining:
				kind = Stop
			case !poolconfigurations.IsClearedPoolIntent(key) && g.resumeAfterClear && !g.Paused && !g.Mining:
				kind = Start
			default:
				continue
			}
		}
		if !g.Managed || g.ID == "default" || selected != len(g.Members) {
			return Step{}, &unsupportedAssignmentError{"moving boards with custom operator policy requires operator policy review"}
		}
		return Step{Kind: kind, GroupID: g.ID, ExpectedRevision: g.Revision, ConfigRevision: key}, nil
	}
	// A pool-only edit of tuned groups must not reconcile unrelated groups.
	if tunedTargets == len(targets) {
		return Step{Kind: Done}, nil
	}
	return Step{}, nil
}
