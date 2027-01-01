package service

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/vsamtuc/mcm/internal/driver"
	"github.com/vsamtuc/mcm/pkg/course"
	"github.com/vsamtuc/mcm/pkg/resource"
)

func (s *Service) driverFor(ctx context.Context, set resource.ResourceSet) (driver.Driver, error) {
	c, err := s.store.GetResourceClass(ctx, set.ResourceClassID)
	if err != nil {
		return nil, err
	}
	d, ok := s.drivers.Lookup(c)
	if !ok {
		return nil, resource.ErrUnavailable
	}
	return d, nil
}

func (s *Service) acquireGrant(
	ctx context.Context,
	cid, tid, sid, setID int64,
	spec map[string]interface{},
) (resource.Resource, error) {
	if sid <= 0 {
		return resource.Resource{}, course.ErrForbidden
	}
	if len(spec) > 0 {
		return resource.Resource{}, resource.ErrConfiguration
	}
	set, err := s.store.GetResourceSet(ctx, setID)
	if err != nil ||
		set.CourseID != cid ||
		!set.OwnerType.Supported() ||
		(set.OwnerType == resource.OwnerTypeStudent) != (tid == 0) {
		return resource.Resource{}, course.ErrForbidden
	}
	if set.Deleting {
		return resource.Resource{}, resource.ErrSetDeleting
	}
	d, err := s.driverFor(ctx, set)
	if err != nil {
		return resource.Resource{}, err
	}
	p, err := s.loadProvisioner(ctx, set.ProvisionerID)
	if err != nil {
		return resource.Resource{}, err
	}
	if err = s.drivers.ValidateSet(ctx, d, set, p); err != nil {
		return resource.Resource{}, err
	}
	if s.vault == nil && driver.RequiresSecrets(d, set) {
		return resource.Resource{}, resource.ErrSecretsUnavailable
	}
	claim := uuid.NewString()
	build := func(
		id int64,
		c course.Course,
		t driver.TeamInfo,
		student resource.StudentInfo,
		deps map[string]resource.Resource,
		taken map[string]bool,
	) (json.RawMessage, error) {
		in := driver.SpecInput{
			ClaimID:      claim,
			TakenNames:   taken,
			ResourceID:   id,
			Set:          set,
			Dependencies: deps,
			Course:       driver.CourseInfo{ID: c.ID, Code: c.Code, Term: c.Term},
		}
		if set.OwnerType != resource.OwnerTypeStudent {
			in.Team = &t
		}
		if set.OwnerType != resource.OwnerTypeTeam {
			in.Student = &student
		}
		spec, err := s.drivers.BuildSpec(ctx, d, in)
		if err != nil {
			return nil, resource.ErrConfiguration
		}
		return spec, nil
	}
	now := time.Now()
	r, err := s.store.AcquireGrant(ctx, cid, sid, tid, resource.Resource{
		ResourceSetID: setID,
		DesiredState:  resource.Present,
		Generation:    1,
		Phase:         resource.Pending,
		NextAttempt:   &now,
	}, build)
	if err == nil {
		s.notify()
	}
	return r, err
}

func (s *Service) teamResources(ctx context.Context, cid int64, teams []course.Team) error {
	if !slices.ContainsFunc(teams, func(t course.Team) bool { return t.Status == course.Finalized }) {
		return nil
	}
	sets, err := s.store.ListResourceSetsByCourse(ctx, cid)
	if err != nil {
		return err
	}
	for _, set := range sets {
		if set.OwnerType != resource.OwnerTypeTeam {
			continue
		}
		class, err := s.store.GetResourceClass(ctx, set.ResourceClassID)
		if err != nil {
			return err
		}
		items, err := s.store.ListResourcesBySet(ctx, set.ID)
		if err != nil {
			return err
		}
		limit, err := set.OwnerLimit()
		if err != nil {
			return err
		}
		ids := map[int64][]int64{}
		bindings := map[int64]map[int64]map[string]int64{}
		names := map[int64]map[int64]string{}
		secrets := map[int64]map[int64]bool{}
		blocked := map[int64]map[int64]bool{}
		phases := map[int64]map[int64]string{}
		for _, r := range items {
			if phases[r.OwnerID] == nil {
				phases[r.OwnerID] = map[int64]string{}
				bindings[r.OwnerID] = map[int64]map[string]int64{}
				blocked[r.OwnerID] = map[int64]bool{}
				secrets[r.OwnerID] = map[int64]bool{}
				names[r.OwnerID] = map[int64]string{}
			}
			phases[r.OwnerID][r.ID] = string(r.Phase)
			bindings[r.OwnerID][r.ID] = r.Dependencies
			blocked[r.OwnerID][r.ID] = r.HasDependents
			if name := r.PublicName(); name != "" {
				names[r.OwnerID][r.ID] = name
			}
			if canReveal(set, r) {
				secrets[r.OwnerID][r.ID] = true
			}
			ids[r.OwnerID] = append(ids[r.OwnerID], r.ID)
		}
		for i, t := range teams {
			if t.Status == course.Finalized {
				teams[i].Resources = append(t.Resources, course.TeamResource{
					SetName:       set.Name,
					PublicNames:   names[t.ID],
					HasSecrets:    secrets[t.ID],
					ExpiresAt:     set.ExpiresAt,
					Dependencies:  set.Dependencies,
					Bindings:      bindings[t.ID],
					HasDependents: blocked[t.ID],
					Deleting:      set.Deleting,
					SetID:         set.ID,
					Name:          class.Name,
					IDs:           ids[t.ID],
					Limit:         limit,
					Phases:        phases[t.ID],
				})
			}
		}
	}
	for i := range teams {
		active := map[int64]bool{}
		for _, set := range teams[i].Resources {
			for _, id := range set.IDs {
				if set.Phases[id] == string(resource.Active) && !set.Deleting {
					active[set.SetID] = true
				}
			}
		}
		for j := range teams[i].Resources {
			set := &teams[i].Resources[j]

			for _, target := range set.Dependencies {
				if !active[target] {
					set.Blocked = true
				}
			}
		}
	}
	return nil
}

func (s *Service) changeTeamResource(
	ctx context.Context,
	cid, actor int64,
	m course.TeamChange,
) (course.Team, error) {
	if m.TeamID <= 0 {
		return course.Team{}, course.ErrTeamInput
	}
	if m.Action == "acquire" {
		set, err := s.store.GetResourceSet(ctx, m.SetID)
		if err != nil || set.OwnerType != resource.OwnerTypeTeam {
			return course.Team{}, course.ErrForbidden
		}
		if _, err := s.acquireGrant(ctx, cid, m.TeamID, actor, m.SetID, nil); err != nil {
			return course.Team{}, err
		}
	} else {
		r, err := s.store.GetResource(ctx, m.ResourceID)
		if err != nil {
			return course.Team{}, err
		}
		set, err := s.store.GetResourceSet(ctx, r.ResourceSetID)
		if err != nil {
			return course.Team{}, err
		}
		if m.TeamID <= 0 || r.OwnerID != m.TeamID || set.CourseID != cid || set.OwnerType != resource.OwnerTypeTeam {
			return course.Team{}, course.ErrForbidden
		}
		if err = s.requestRelease(ctx, r.ID, actor, m.Cascade); err != nil {
			return course.Team{}, err
		}
	}
	teams, err := s.ListTeams(ctx, cid)
	if err != nil {
		return course.Team{}, err
	}
	for _, t := range teams {
		if t.ID == m.TeamID {
			return t, nil
		}
	}
	return course.Team{}, course.ErrTeamMissing
}

func (s *Service) AcquireGrant(ctx context.Context, cid, setID int64) (resource.Grant, error) {
	set, err := s.store.GetResourceSet(ctx, setID)
	if err != nil || set.CourseID != cid {
		return resource.Grant{}, course.ErrForbidden
	}
	item, err := s.AllocateResource(ctx, setID, nil)
	return grantView(set, item), err
}

// AcquireGrantForStudent resolves a unique username within the managed
// course. The manager remains the caller throughout the request.
func (s *Service) AcquireGrantForStudent(
	ctx context.Context,
	cid, setID int64,
	username string,
) (resource.Grant, error) {
	roster, err := s.CourseRoster(ctx, cid)
	if err != nil {
		return resource.Grant{}, err
	}
	names := course.Usernames{}
	for _, entry := range roster {
		names[entry.StudentID] = entry.Username
	}
	sid := names.Resolve(username)
	if sid == 0 {
		return resource.Grant{}, course.ErrTeamUsername
	}
	set, err := s.store.GetResourceSet(ctx, setID)
	if err != nil {
		return resource.Grant{}, err
	}
	if set.CourseID != cid {
		return resource.Grant{}, course.ErrForbidden
	}
	item, err := s.allocateForStudent(ctx, set, sid, nil)
	if err != nil {
		return resource.Grant{}, err
	}
	return grantView(set, item), nil
}

func grantView(set resource.ResourceSet, r resource.Resource) resource.Grant {
	return resource.Grant{
		PublicName:    r.PublicName(),
		HasSecrets:    canReveal(set, r),
		CreatedAt:     r.CreatedAt,
		Releasing:     r.DesiredState == resource.Absent,
		ID:            r.ID,
		SetID:         set.ID,
		OwnerType:     set.OwnerType,
		OwnerID:       r.OwnerID,
		TeamID:        r.TeamID,
		Phase:         r.Phase,
		Dependencies:  r.Dependencies,
		HasDependents: r.HasDependents,
	}
}

func (s *Service) Grants(ctx context.Context, cid int64) ([]resource.Grant, error) {
	visible, err := s.resourceVisibility(ctx, cid)
	if err != nil {
		return nil, err
	}
	sets, err := s.store.ListResourceSetsByCourse(ctx, cid)
	if err != nil {
		return nil, err
	}
	out := []resource.Grant{}
	for _, set := range sets {
		if !set.OwnerType.Supported() {
			continue
		}
		items, err := s.store.ListResourcesBySet(ctx, set.ID)
		if err != nil {
			return nil, err
		}
		class, err := s.store.GetResourceClass(ctx, set.ResourceClassID)
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			if visible(set.OwnerType, item.OwnerID) {
				grant := grantView(set, item)
				if grant.HasSecrets && class.Name == driver.CredentialsClass {
					grant.HasSecrets = driver.CertificateExpiry(item.Status).After(time.Now()) &&
						s.requireStudentOrAdmin(ctx, item.OwnerID) == nil
				}
				out = append(out, grant)
			}
		}
	}
	return out, nil
}

func (s *Service) ReleaseGrant(ctx context.Context, cid, id int64, cascade bool) error {
	actor, err := s.teamActor(ctx, cid)
	if err != nil {
		return err
	}
	item, err := s.store.GetResource(ctx, id)
	if err != nil {
		return err
	}
	set, err := s.store.GetResourceSet(ctx, item.ResourceSetID)
	if err != nil || set.CourseID != cid || !set.OwnerType.Supported() {
		return course.ErrForbidden
	}
	return s.requestRelease(ctx, id, actor, cascade)
}

func (s *Service) ReleaseAllGrants(ctx context.Context, cid int64, expected resource.ReleasePlan) error {
	if err := s.requireCourseManager(ctx, cid); err != nil {
		return err
	}
	if err := s.store.RequestGrantReleases(ctx, cid, expected); err != nil {
		return err
	}
	s.notify()
	return nil
}

func (s *Service) PreviewGrantReleases(ctx context.Context, cid int64) (resource.ReleasePlan, error) {
	if err := s.requireCourseManager(ctx, cid); err != nil {
		return resource.ReleasePlan{}, err
	}
	grants, err := s.Grants(ctx, cid)
	if err != nil {
		return resource.ReleasePlan{}, err
	}
	return resource.PlanRelease(cid, grants), nil
}
