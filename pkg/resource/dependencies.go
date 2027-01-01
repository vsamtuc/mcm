package resource

import (
	"errors"
	"fmt"
	"slices"
)

var (
	ErrSetName       = errors.New("resource set name already exists in this course")
	ErrDependency    = errors.New("invalid resource set dependency")
	ErrPrerequisite  = errors.New("an active prerequisite grant is required")
	ErrAmbiguous     = errors.New("prerequisite sets must have a limit of one per owner")
	ErrDependents    = errors.New("release dependent grants first or ask a course manager for a cascading release")
	ErrDependentSets = errors.New("remove dependent resource sets first")
)

// DependencyType is a named input declared by a driver. A bound optional
// input is mandatory for every allocation in that set.
type DependencyType struct {
	Class   string            `json:"class"`
	Version string            `json:"version"`
	Owner   ResourceOwnerType `json:"owner_type,omitempty"`
	// Owners maps each dependent owner type to its prerequisite owner when it varies.
	Owners          map[ResourceOwnerType]ResourceOwnerType `json:"owner_by_type,omitempty"`
	SameProvisioner bool                                    `json:"same_provisioner,omitempty"`
	Required        bool                                    `json:"required"`
}

// Bindings maps input names to set IDs on sets, or concrete grant IDs on grants.
type Bindings map[string]int64

// A membership has both identities. A personal or shared grant must
// never depend on the particular member who happens to request it.
func (owner ResourceOwnerType) CanUse(target ResourceOwnerType) bool {
	return owner == target || owner == OwnerTypeStudentInTeam && (target == OwnerTypeStudent || target == OwnerTypeTeam)
}

func (owner ResourceOwnerType) Supported() bool {
	return owner == OwnerTypeStudent || owner == OwnerTypeTeam || owner == OwnerTypeStudentInTeam
}

// Scope derives both parts of the grant key from a verified request.
func (owner ResourceOwnerType) Scope(student, team int64) (int64, int64) {
	switch owner {
	case OwnerTypeStudent:
		return student, 0
	case OwnerTypeTeam:
		return team, 0
	case OwnerTypeStudentInTeam:
		return student, team
	}
	return 0, 0
}

func (d DependencyType) OwnerFor(owner ResourceOwnerType) ResourceOwnerType {
	if d.Owners != nil {
		return d.Owners[owner]
	}
	return d.Owner
}

func (d DependencyType) Matches(class ResourceClass, set, target ResourceSet) bool {
	return d.Class == class.Name && d.Version == class.Version &&
		d.OwnerFor(set.OwnerType) == target.OwnerType &&
		(!d.SameProvisioner || set.ProvisionerID == target.ProvisionerID)
}

// Resolve binds only active grants from the already authorized owner's
// candidates. Persist the returned IDs so retries never reselect a grant.
func Resolve(sets Bindings, candidates []Resource) (Bindings, map[string]Resource, error) {
	ids := Bindings{}
	deps := map[string]Resource{}
	for name, setID := range sets {
		for _, r := range candidates {
			if r.ResourceSetID != setID || r.DesiredState != Present || r.Phase != Active {
				continue
			}
			if _, exists := ids[name]; exists {
				return nil, nil, fmt.Errorf("%w for %s (set #%d)", ErrAmbiguous, name, setID)
			}
			ids[name] = r.ID
			deps[name] = r
		}
		if ids[name] == 0 {
			return nil, nil, fmt.Errorf("%w for %s (set #%d)", ErrPrerequisite, name, setID)
		}
	}
	return ids, deps, nil
}

// RemovalPlan counts each reachable set once, even when paths converge.
type RemovalPlan struct {
	IDs   []int64 `json:"ids"`
	Count int     `json:"count"`
}

func (p RemovalPlan) Key() string { return fmt.Sprint(p.IDs) }
func (p RemovalPlan) Check(opts Removal) error {
	if len(p.IDs) == 0 {
		return ErrNotFound
	}
	if len(p.IDs) > 1 && !opts.Cascade {
		return ErrDependentSets
	}
	if opts.Expected != nil && *opts.Expected != p.Count || opts.ExpectedSets != "" && opts.ExpectedSets != p.Key() {
		return ErrSetChanged
	}
	return nil
}
func Plan(root int64, sets []ResourceSet) RemovalPlan {
	children := map[int64][]int64{}
	counts := map[int64]int{}
	for _, set := range sets {
		counts[set.ID] = set.AllocationCount
		for _, target := range set.Dependencies {
			children[target] = append(children[target], set.ID)
		}
	}
	var plan RemovalPlan
	queue := []int64{root}
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		count, ok := counts[id]
		if !ok {
			continue
		}
		delete(counts, id)
		plan.IDs = append(plan.IDs, id)
		plan.Count += count
		queue = append(queue, children[id]...)
	}
	slices.Sort(plan.IDs)
	return plan
}
