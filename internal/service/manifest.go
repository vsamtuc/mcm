package service

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"

	"github.com/vsamtuc/mcm/internal/driver"
	"github.com/vsamtuc/mcm/pkg/application"
	"github.com/vsamtuc/mcm/pkg/auth"
	"github.com/vsamtuc/mcm/pkg/course"
	"github.com/vsamtuc/mcm/pkg/naming"
	"github.com/vsamtuc/mcm/pkg/resource"
)

func (s *Service) instructorNames(ctx context.Context) (course.Usernames, error) {
	professors, err := s.store.ListProfessors(ctx)
	if err != nil {
		return nil, err
	}
	names := course.Usernames{}
	for _, p := range professors {
		names[p.ID] = p.Name
	}
	return names, nil
}

func (s *Service) ImportCourse(ctx context.Context, spec application.CourseSpec) (course.Course, error) {
	u, ok := auth.UserFrom(ctx)
	if !ok {
		return course.Course{}, course.ErrUnauthenticated
	}
	if !u.HasAnyRole("professor", "admin") {
		return course.Course{}, course.ErrForbidden
	}
	in := course.CreateCourseInput{
		EnrollmentPassword: spec.EnrollmentPassword,
		Code:               spec.Code, Title: spec.Title, Term: spec.Term, AddDropDeadline: spec.Deadline,
		MinTeamSize: spec.MinTeamSize, MaxTeamSize: spec.MaxTeamSize, TeamPolicy: spec.TeamPolicy, TeamLockDate: spec.TeamLockDate,
	}
	if err := course.ValidateCreate(in); err != nil {
		return course.Course{}, err
	}
	names, err := s.instructorNames(ctx)
	if err != nil {
		return course.Course{}, err
	}
	seen := map[int64]bool{}
	for _, name := range slices.Sorted(maps.Keys(spec.Instructors)) {
		id, role := names.Resolve(name), spec.Instructors[name]
		if id == 0 || seen[id] || (role != "primary" && role != "assistant") {
			return course.Course{}, fmt.Errorf("invalid or ambiguous instructor %q or role %q", name, role)
		}
		seen[id] = true
		in.Instructors = append(in.Instructors, course.Instructor{ProfessorID: id, Role: role})
	}
	in, err = s.prepareCourse(ctx, in)
	if err != nil {
		return course.Course{}, err
	}
	if err = s.ensureInstructorAccess(ctx, course.Course{Instructors: in.Instructors}); err != nil {
		return course.Course{}, err
	}
	sets, err := s.planSets(ctx, spec)
	if err != nil {
		return course.Course{}, err
	}
	return s.store.ImportCourse(ctx, in, spec.Active == nil || *spec.Active, sets)
}

// orderSets accepts forward references. A visiting node indicates a cycle.
func orderSets(sets map[string]application.SetSpec) ([]string, error) {
	var order []string
	visiting := map[string]bool{}
	var visit func(string) error
	visit = func(name string) error {
		set, ok := sets[name]
		if !ok || !naming.ValidLabel(name) {
			return fmt.Errorf("unknown or invalid resource set %q", name)
		}
		if active, visited := visiting[name]; visited {
			if active {
				return fmt.Errorf("dependency cycle at %q", name)
			}
			return nil
		}
		visiting[name] = true
		for _, dep := range slices.Sorted(maps.Values(set.Dependencies)) {
			if err := visit(dep); err != nil {
				return err
			}
		}
		visiting[name] = false
		order = append(order, name)
		return nil
	}
	for _, name := range slices.Sorted(maps.Keys(sets)) {
		if err := visit(name); err != nil {
			return nil, err
		}
	}
	return order, nil
}

func (s *Service) planSets(ctx context.Context, spec application.CourseSpec) ([]resource.ResourceSet, error) {
	order, err := orderSets(spec.Sets)
	if err != nil {
		return nil, err
	}
	classes, err := s.ListResourceClasses(ctx)
	if err != nil {
		return nil, err
	}
	targets, err := s.store.ListProvisioners(ctx)
	if err != nil {
		return nil, err
	}
	byName := map[string]int64{}
	for _, p := range targets {
		byName[p.Name] = p.ID
	}
	for class, target := range spec.Defaults {
		_, ok := byName[target]
		if !ok || !slices.ContainsFunc(classes, func(c resource.ResourceClass) bool { return c.Name == class }) {
			return nil, fmt.Errorf("invalid default provisioner %q for %q", target, class)
		}
	}
	var plan []resource.ResourceSet
	ids := map[string]int64{}
	lookup := func(_ context.Context, id int64) (resource.ResourceSet, error) {
		if id < 1 || id > int64(len(plan)) {
			return resource.ResourceSet{}, resource.ErrDependency
		}
		return plan[id-1], nil
	}
	for _, name := range order {
		in := spec.Sets[name]
		i := slices.IndexFunc(classes, func(c resource.ResourceClass) bool { return c.Name == in.Class && c.Version == in.Version })
		if i < 0 {
			return nil, fmt.Errorf("set %q: unknown class %q version %q", name, in.Class, in.Version)
		}
		target := in.Provisioner
		if target == "" {
			target = spec.Defaults[in.Class]
		}
		if target == "" {
			target = "Null"
		}
		pid, ok := byName[target]
		if !ok {
			return nil, fmt.Errorf("set %q: unknown provisioner %q", name, target)
		}
		raw, err := marshalSpec(in.Spec)
		if err != nil {
			return nil, err
		}
		set := resource.ResourceSet{
			ID: int64(len(plan) + 1), Name: name, ResourceClassID: classes[i].ID,
			ProvisionerID: pid, OwnerType: in.Owner, ExpiresAt: in.ExpiresAt, Spec: raw, Dependencies: resource.Bindings{},
		}
		for key, dep := range in.Dependencies {
			set.Dependencies[key] = ids[dep]
		}
		if err = s.validateSet(ctx, set, lookup); err != nil {
			return nil, fmt.Errorf("set %q: %w", name, err)
		}
		ids[name] = set.ID
		plan = append(plan, set)
	}
	return plan, nil
}

func (s *Service) ExportCourse(ctx context.Context, ref string) (application.CourseManifest, error) {
	var out application.CourseManifest
	courses, err := s.ManagedCourses(ctx)
	if err != nil {
		return out, err
	}
	for _, c := range courses {
		if c.Code != ref && strconv.FormatInt(c.ID, 10) != ref {
			continue
		}
		names, err := s.instructorNames(ctx)
		if err != nil {
			return out, err
		}
		password, err := s.EnrollmentPassword(ctx, c.ID)
		if err != nil {
			return out, err
		}
		spec := application.CourseSpec{
			EnrollmentPassword: password,
			Code:               c.Code, Title: c.Title, Term: c.Term, Active: &c.Active, Deadline: c.AddDropDeadline,
			TeamPolicy: c.TeamPolicy, MinTeamSize: &c.MinTeamSize, MaxTeamSize: &c.MaxTeamSize,
			TeamLockDate: c.TeamLockDate, Instructors: map[string]string{},
		}
		for _, inst := range c.Instructors {
			name := names[inst.ProfessorID]
			if names.Resolve(name) != inst.ProfessorID {
				return out, fmt.Errorf("cannot export ambiguous instructor %q", name)
			}
			spec.Instructors[name] = inst.Role
		}
		spec.Sets, err = s.exportSets(ctx, c.ID)
		if err != nil {
			return out, err
		}
		return application.CourseManifest{APIVersion: application.ManifestVersion, Kind: "Course", Spec: spec}, nil
	}
	return out, course.ErrNotFound
}

func (s *Service) exportSets(ctx context.Context, cid int64) (map[string]application.SetSpec, error) {
	sets, err := s.store.ListResourceSetsByCourse(ctx, cid)
	if err != nil {
		return nil, err
	}
	targets, err := s.store.ListProvisioners(ctx)
	if err != nil {
		return nil, err
	}
	provisioners := map[int64]string{}
	for _, p := range targets {
		provisioners[p.ID] = p.Name
	}
	names := map[int64]string{}
	used := map[string]bool{}
	for _, rs := range sets {
		if !rs.Deleting && rs.Name != "" {
			names[rs.ID] = rs.Name
			used[rs.Name] = true
		}
	}
	for _, rs := range sets {
		if rs.Deleting || rs.Name != "" {
			continue
		}
		name := fmt.Sprintf("set-%d", rs.ID)
		for i := 1; used[name]; i++ {
			name = fmt.Sprintf("set-%d-%d", rs.ID, i)
		}
		names[rs.ID] = name
		used[name] = true
	}
	out := map[string]application.SetSpec{}
	for _, rs := range sets {
		if rs.Deleting {
			continue
		}
		class, err := s.store.GetResourceClass(ctx, rs.ResourceClassID)
		if err != nil {
			return nil, err
		}
		set := application.SetSpec{
			Class: class.Name, Version: class.Version, Owner: rs.OwnerType,
			Provisioner: provisioners[rs.ProvisionerID], ExpiresAt: rs.ExpiresAt, Dependencies: map[string]string{},
		}
		if set.Provisioner == "" {
			return nil, resource.ErrNotFound
		}
		if err = json.Unmarshal(rs.Spec, &set.Spec); err != nil {
			return nil, err
		}
		for key, id := range rs.Dependencies {
			if names[id] == "" {
				return nil, resource.ErrDependency
			}
			set.Dependencies[key] = names[id]
		}
		out[names[rs.ID]] = set
	}
	return out, nil
}

// ExportProvisioner never returns the encrypted record or a bearer token.
func (s *Service) ExportProvisioner(ctx context.Context, ref string) (application.ProvisionerManifest, error) {
	var out application.ProvisionerManifest
	targets, err := s.ListProvisioners(ctx)
	if err != nil {
		return out, err
	}
	var match *resource.ProvisionerInfo
	for _, p := range targets {
		if p.Name == ref || strconv.FormatInt(p.ID, 10) == ref {
			if match != nil {
				return out, fmt.Errorf("ambiguous provisioner %q", ref)
			}
			match = &p
		}
	}
	if match == nil {
		return out, resource.ErrNotFound
	}
	if match.ID == 0 {
		return out, resource.ErrBuiltin
	}
	p, err := s.loadProvisioner(ctx, match.ID)
	if err != nil {
		return out, err
	}
	var public map[string]any
	switch p.Type {
	case "demo", driver.LocalKubernetesType:
		if err = s.drivers.Provisioners.ValidateChange(p.Type, p.Spec, p.Spec); err != nil {
			return out, err
		}
		if err = json.Unmarshal(p.Spec, &public); err != nil {
			return out, resource.ErrConfiguration
		}
	case driver.KubernetesType:
		var config struct {
			Server               string `json:"server"`
			CertificateAuthority string `json:"certificateAuthority"`
			driver.CertificateOptions
		}
		if err = json.Unmarshal(p.Spec, &config); err != nil {
			return out, resource.ErrConfiguration
		}
		public = map[string]any{"server": config.Server, "approveClientCSRs": config.Approve}
		if config.ClientServer != "" {
			public["clientServer"] = config.ClientServer
		}
		if config.CertificateAuthority != "" {
			public["certificateAuthority"] = config.CertificateAuthority
		}
	default:
		return out, resource.ErrUnavailable
	}
	out.APIVersion = application.ManifestVersion
	out.Kind = "Provisioner"
	out.Spec = application.ProvisionerSpec{Name: p.Name, Type: p.Type, Config: public}
	return out, nil
}
