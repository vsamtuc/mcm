package postgres

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/vsamtuc/mcm/internal/driver"
	"github.com/vsamtuc/mcm/internal/service"
	"github.com/vsamtuc/mcm/internal/store/memory"
	testpg "github.com/vsamtuc/mcm/internal/testsupport/postgres"
	"github.com/vsamtuc/mcm/internal/testsupport/secret"
	"github.com/vsamtuc/mcm/pkg/auth"
	"github.com/vsamtuc/mcm/pkg/course"
	"github.com/vsamtuc/mcm/pkg/resource"
	"github.com/vsamtuc/mcm/pkg/store"
)

func TestDependencies(t *testing.T) {
	t.Run("memory", func(t *testing.T) { exerciseDependencies(t, memory.New()) })
	t.Run("postgres", func(t *testing.T) {
		if testing.Short() {
			t.Skip("requires PostgreSQL")
		}
		db := openDB(t, testpg.Start(t.Context(), t).ConnURI())
		applyMigrations(t, db)
		exerciseDependencies(t, New(db))
	})
}

func exerciseDependencies(t *testing.T, st interface {
	store.Store
	driver.Catalog
}) {
	ctx := t.Context()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	reg, err := driver.New(driver.Demo{}, driver.Namespace{})
	check(err)
	defer reg.Provisioners.Close()
	check(reg.Sync(ctx, st))
	svc := service.NewWithDrivers(st, nil, reg).WithSecrets(&secret.Fake{})
	admin := auth.WithUser(ctx, auth.User{Subject: "admin", Roles: []string{"admin"}})
	target, err := svc.CreateProvisioner(admin, resource.ProvisionerInput{Type: "demo", Name: "secure", Spec: []byte(`{"unhealthy":true}`)})
	check(err)
	stored, err := st.GetProvisioner(ctx, target.ID)
	check(err)
	if !bytes.Contains(stored.Spec, []byte("transit_ciphertext")) || bytes.Contains(stored.Spec, []byte("unhealthy")) {
		t.Fatal("plaintext provisioner spec")
	}
	if err = svc.CheckProvisioner(admin, target.ID); !errors.Is(err, resource.ErrUnhealthy) {
		t.Fatal("provisioner decryption", err)
	}
	check(svc.DeleteProvisioner(admin, target.ID))
	max := 3
	newCourse := func(code string) int64 {
		c, err := svc.CreateCourse(admin, course.CreateCourseInput{Code: code, Title: "Lab", Term: "Spring", AddDropDeadline: time.Now().Add(time.Hour), MaxTeamSize: &max})
		check(err)
		return c.ID
	}
	cid := newCourse("CS")
	student := func(n int) context.Context {
		u := auth.WithUser(ctx, auth.User{Subject: fmt.Sprintf("00000000-0000-0000-0000-%012d", n), Username: fmt.Sprint("student", n), Roles: []string{"student"}})
		check(svc.EnsureProfile(u))
		check(svc.SetMyEnrollment(u, cid, true, ""))
		return u
	}
	alice, bob := student(1), student(2)
	const personal = resource.OwnerTypeStudent
	const shared = resource.OwnerTypeTeam
	const member = resource.OwnerTypeStudentInTeam
	makeSet := func(owner resource.ResourceOwnerType, limit int, deps resource.Bindings) int64 {
		t.Helper()
		pid := int64(0)
		if owner == member {
			pid = 1
		}
		set, err := svc.CreateResourceSet(admin, cid, "", 1, pid, owner, map[string]any{"limit": limit, "credential": true}, deps, nil)
		check(err)
		return set.ID
	}
	account := makeSet(personal, 1, nil)
	ns := makeSet(shared, 1, nil)
	multi := makeSet(shared, 2, nil)
	for _, bad := range []resource.Bindings{{"bad": ns}, {"namespace": account}, {"namespace": multi}, {"account": ns}, {"namespace": 9999}} {
		if _, err := svc.CreateResourceSet(admin, cid, "", 1, 0, member, nil, bad, nil); err == nil {
			t.Fatal("invalid binding", bad)
		}
	}
	if _, err = svc.CreateResourceSet(admin, newCourse("OTHER"), "", 1, 0, member, nil, resource.Bindings{"account": account}, nil); !errors.Is(err, resource.ErrDependency) {
		t.Fatal(err)
	}
	if _, err = svc.CreateResourceSet(admin, cid, "", 1, 0, shared, nil, resource.Bindings{"account": account}, nil); !errors.Is(err, resource.ErrDependency) {
		t.Fatal(err)
	}
	pod := makeSet(member, 1, resource.Bindings{"account": account, "namespace": ns})
	leaf := makeSet(member, 1, resource.Bindings{"account": account, "member": pod})
	acquire := func(user context.Context, set int64) resource.Grant {
		t.Helper()
		g, err := svc.AcquireGrant(user, cid, set)
		check(err)
		return g
	}
	process := func(id int64) { t.Helper(); check(svc.ProcessResource(ctx, id)) }
	get := func(id int64) resource.Resource { t.Helper(); g, err := st.GetResource(ctx, id); check(err); return g }
	// A back edge would turn a prerequisite into its own descendant.
	original, err := st.GetResourceSet(ctx, account)
	check(err)
	original.Dependencies = resource.Bindings{"account": account}
	if err = st.UpdateResourceSet(ctx, original); !errors.Is(err, resource.ErrDependency) {
		t.Fatal("rewired existing set", err)
	}
	original.Dependencies = nil
	original.Spec = []byte(`{"limit":2}`)
	if err = st.UpdateResourceSet(ctx, original); !errors.Is(err, resource.ErrAmbiguous) {
		t.Fatal("raised prerequisite limit", err)
	}
	_, err = svc.SetCourseInactive(admin, cid)
	check(err)
	if _, err = svc.AcquireGrant(alice, cid, account); !errors.Is(err, resource.ErrCourseInactive) {
		t.Fatal("inactive course", err)
	}
	if _, err = svc.AcquireGrantForStudent(admin, cid, account, "student1"); !errors.Is(err, resource.ErrCourseInactive) {
		t.Fatal("inactive delegated acquisition", err)
	}
	_, err = svc.SetCourseActive(admin, cid)
	check(err)
	a, err := svc.AcquireGrantForStudent(admin, cid, account, "student1")
	check(err)
	if a.OwnerID != 1 {
		t.Fatal("personal owner", a)
	}
	if _, err = svc.AcquireGrantForStudent(admin, cid, ns, "student1"); !errors.Is(err, course.ErrFinalizedOnly) {
		t.Fatal("team grant without membership", err)
	}
	process(a.ID)
	if _, err = svc.AcquireGrant(alice, cid, pod); err == nil {
		t.Fatal("membership grant without a team")
	}
	team, err := svc.CreateTeam(alice, course.CreateTeamInput{CourseID: cid, Name: "alpha"})
	check(err)
	_, err = svc.TeamAddMember(admin, team.ID, 2)
	check(err)
	_, err = svc.ChangeTeam(admin, cid, course.TeamChange{Action: "finalize", TeamID: team.ID})
	check(err)
	n, err := svc.AcquireGrantForStudent(admin, cid, ns, "student2")
	check(err)
	if n.OwnerID != team.ID {
		t.Fatal("shared owner", n)
	}
	if _, err = svc.AcquireGrant(alice, cid, pod); !errors.Is(err, resource.ErrPrerequisite) {
		t.Fatal("pending namespace", err)
	}
	process(n.ID)
	{
		// Advance only the expiration scan so both stores exercise the exact boundary.
		end := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
		timed, err := svc.CreateResourceSet(admin, cid, "", 1, 0, personal, nil, nil, &end)
		check(err)
		later := end.Add(time.Hour)
		child, err := svc.CreateResourceSet(admin, cid, "", 1, 1, member, nil, resource.Bindings{"account": timed.ID, "namespace": ns}, &later)
		check(err)
		saved, err := st.GetResourceSet(ctx, child.ID)
		check(err)
		if saved.ExpiresAt == nil || !saved.ExpiresAt.Equal(end) {
			t.Fatal("missing prerequisite deadline", saved)
		}
		rootGrant := acquire(alice, timed.ID)
		process(rootGrant.ID)
		childGrant := acquire(alice, child.ID)
		check(st.ExpireGrants(ctx, end.Add(-time.Second)))
		if get(rootGrant.ID).Phase != resource.Active {
			t.Fatal("premature expiration")
		}
		check(st.ExpireGrants(ctx, end))
		check(st.ExpireGrants(ctx, later))
		for _, id := range []int64{rootGrant.ID, childGrant.ID} {
			item := get(id)
			if item.DesiredState != resource.Absent || item.Generation != 2 || item.Phase != resource.Deleting {
				t.Fatal("expiration should request cleanup once", item)
			}
		}
		due, err := st.DueResources(ctx, later)
		check(err)
		if len(due) != 1 || due[0].ID != childGrant.ID || get(n.ID).Phase != resource.Active {
			t.Fatal("unexpected cleanup order", due)
		}
		for _, id := range []int64{childGrant.ID, rootGrant.ID} {
			item := get(id)
			now := time.Now()
			item.NextAttempt = &now
			check(st.SaveProgress(ctx, item))
			process(id)
			if _, err = st.GetResource(ctx, id); !errors.Is(err, resource.ErrNotFound) {
				t.Fatal("cleanup failed", err)
			}
		}
		check(svc.RemoveResourceSet(admin, cid, timed.ID, resource.Removal{Cascade: true}))
	}
	if _, err = svc.AcquireGrant(bob, cid, pod); !errors.Is(err, resource.ErrPrerequisite) {
		t.Fatal("used another student's account", err)
	}
	p, err := svc.AcquireGrantForStudent(admin, cid, pod, "student1")
	check(err)
	if p.Dependencies["account"] != a.ID || p.Dependencies["namespace"] != n.ID || p.TeamID != team.ID || p.OwnerID != 1 {
		t.Fatal(p)
	}
	process(p.ID)
	for _, user := range []context.Context{alice, bob, admin} {
		value, e := svc.GrantSecrets(user, cid, n.ID)
		check(e)
		if len(value) == 0 || get(n.ID).SecretsCiphertext == "" {
			t.Fatal("missing encrypted team credentials")
		}
	}
	if _, e := svc.GrantSecrets(bob, cid, p.ID); !errors.Is(e, course.ErrForbidden) {
		t.Fatal("membership leak", e)
	}
	if _, e := svc.GrantSecrets(alice, cid, p.ID); e != nil {
		t.Fatal(e)
	}
	l := acquire(alice, leaf)
	process(l.ID)
	if get(l.ID).Phase != resource.Active {
		t.Fatal("driver did not receive bound grants")
	}
	grants, err := svc.Grants(bob, cid)
	check(err)
	if len(grants) != 1 || grants[0].ID != n.ID {
		t.Fatal("private grant disclosure", grants)
	}
	for _, id := range []int64{a.ID, p.ID, l.ID} {
		if err = svc.ReleaseGrant(bob, cid, id, false); !errors.Is(err, course.ErrForbidden) {
			t.Fatal("released another student's grant", id, err)
		}
	}
	if err = svc.ReleaseGrant(alice, cid, l.ID, true); !errors.Is(err, course.ErrForbidden) {
		t.Fatal("student cascade", err)
	}
	if err = svc.ReleaseGrant(alice, cid, n.ID, false); !errors.Is(err, resource.ErrDependents) {
		t.Fatal("shared dependency", err)
	}
	check(svc.ReleaseGrant(alice, cid, l.ID, false))
	if err = svc.ReleaseGrant(alice, cid, p.ID, false); !errors.Is(err, resource.ErrDependents) {
		t.Fatal("pending dependent", err)
	}
	if _, err = svc.AcquireGrant(alice, cid, leaf); !errors.Is(err, resource.ErrLimit) {
		t.Fatal("capacity freed early", err)
	}
	process(l.ID)
	l = acquire(alice, leaf)
	process(l.ID)
	if err = svc.ReleaseGrant(admin, cid, a.ID, false); !errors.Is(err, resource.ErrDependents) {
		t.Fatal(err)
	}
	if err = svc.RemoveResourceSet(admin, cid, account, resource.Removal{}); !errors.Is(err, resource.ErrDependentSets) {
		t.Fatal(err)
	}
	check(svc.ReleaseGrant(admin, cid, a.ID, true))
	process(a.ID)
	process(p.ID)
	if get(a.ID).Phase != resource.Deleting || get(p.ID).Phase != resource.Deleting {
		t.Fatal("stale worker deleted a prerequisite")
	}
	due, err := st.DueResources(ctx, time.Now())
	check(err)
	if len(due) != 1 || due[0].ID != l.ID {
		t.Fatal("wrong deletion order", due)
	}
	process(l.ID)
	process(p.ID)
	process(a.ID)
	if get(n.ID).Phase != resource.Active {
		t.Fatal("unrelated prerequisite removed")
	}
	a = acquire(alice, account)
	process(a.ID)
	p = acquire(alice, pod)
	process(p.ID)
	_, err = svc.TeamRemoveMember(admin, team.ID, 1)
	check(err)
	if get(p.ID).Phase != resource.Deleting || get(a.ID).Phase != resource.Active || get(n.ID).Phase != resource.Active {
		t.Fatal("membership cleanup crossed scope")
	}
	if _, e := svc.GrantSecrets(alice, cid, n.ID); !errors.Is(e, course.ErrForbidden) {
		t.Fatal("former member could reveal credentials", e)
	}
	if err = svc.ReleaseGrant(alice, cid, n.ID, false); !errors.Is(err, course.ErrForbidden) {
		t.Fatal("former member", err)
	}
	process(p.ID)
	check(svc.ReleaseGrant(alice, cid, a.ID, false))
	process(a.ID)
	a = acquire(alice, account)
	process(a.ID)
	check(svc.SetMyEnrollment(alice, cid, false, ""))
	if get(a.ID).Phase != resource.Deleting {
		t.Fatal("personal grant survived withdrawal")
	}
	process(a.ID)
	b := acquire(bob, account)
	process(b.ID)
	p = acquire(bob, pod)
	process(p.ID)
	l = acquire(bob, leaf)
	process(l.ID)
	// An inactive course keeps existing grants. The explicit bulk operation
	// must include all owners and reject stale confirmations atomically.
	other := newCourse("ISOLATED")
	check(svc.SetMyEnrollment(bob, other, true, ""))
	isolated, err := svc.CreateResourceSet(admin, other, "", 1, 0, personal, nil, nil, nil)
	check(err)
	untouched, err := svc.AcquireGrant(bob, other, isolated.ID)
	check(err)
	process(untouched.ID)
	_, err = svc.SetCourseInactive(admin, cid)
	check(err)
	plan, err := svc.PreviewGrantReleases(admin, cid)
	check(err)
	if plan.Count != 4 || get(b.ID).Phase != resource.Active {
		t.Fatal("deactivation changed grants", plan)
	}
	if err = svc.ReleaseAllGrants(bob, cid, plan); !errors.Is(err, course.ErrForbidden) {
		t.Fatal(err)
	}
	stale := resource.ReleaseSnapshot(cid, []int64{n.ID, b.ID, p.ID, untouched.ID})
	if err = svc.ReleaseAllGrants(admin, cid, stale); !errors.Is(err, resource.ErrGrantsChanged) {
		t.Fatal("accepted stale plan", err)
	}
	if get(b.ID).Phase != resource.Active {
		t.Fatal("partial release")
	}
	check(svc.ReleaseAllGrants(admin, cid, plan))
	if get(untouched.ID).Phase != resource.Active {
		t.Fatal("released another course")
	}
	empty, err := svc.PreviewGrantReleases(admin, cid)
	check(err)
	if empty.Count != 0 {
		t.Fatal(empty)
	}
	check(svc.ReleaseAllGrants(admin, cid, empty))
	process(b.ID)
	if get(b.ID).Phase != resource.Deleting || get(b.ID).Generation != 2 {
		t.Fatal("ignored dependents or repeated release")
	}
	for _, id := range []int64{l.ID, p.ID, b.ID, n.ID} {
		process(id)
		if _, err = st.GetResource(ctx, id); !errors.Is(err, resource.ErrNotFound) {
			t.Fatal("grant survived", id, err)
		}
	}
	_, err = svc.SetCourseActive(admin, cid)
	check(err)
	b = acquire(bob, account)
	process(b.ID)
	n = acquire(bob, ns)
	process(n.ID)
	p = acquire(bob, pod)
	process(p.ID)
	l = acquire(bob, leaf)
	process(l.ID)
	wrong := 4
	if err = svc.RemoveResourceSet(admin, cid, account, resource.Removal{Cascade: true, Expected: &wrong}); !errors.Is(err, resource.ErrSetChanged) {
		t.Fatal(err)
	}
	count := 3
	check(svc.RemoveResourceSet(admin, cid, account, resource.Removal{Cascade: true, Expected: &count}))
	if _, err = svc.AcquireGrant(bob, cid, pod); !errors.Is(err, resource.ErrSetDeleting) {
		t.Fatal(err)
	}
	process(b.ID)
	process(l.ID)
	process(p.ID)
	process(b.ID)
	for _, id := range []int64{account, pod, leaf} {
		if _, err = st.GetResourceSet(ctx, id); !errors.Is(err, resource.ErrNotFound) {
			t.Fatal("set survived", id, err)
		}
	}
	if get(n.ID).Phase != resource.Active {
		t.Fatal("cascade crossed graph")
	}
	// A concurrent release either wins and blocks acquisition, or loses
	// and observes the committed dependent. It cannot succeed alongside it.
	child := makeSet(shared, 1, resource.Bindings{"namespace": ns})
	result := make(chan error, 1)
	go func() { result <- svc.ReleaseGrant(bob, cid, n.ID, false) }()
	_, acquireErr := svc.AcquireGrant(bob, cid, child)
	releaseErr := <-result
	if !(acquireErr == nil && errors.Is(releaseErr, resource.ErrDependents) || errors.Is(acquireErr, resource.ErrPrerequisite) && releaseErr == nil) {
		t.Fatalf("acquire %v, release %v", acquireErr, releaseErr)
	}

	// Namespace reservations span sets, including grants still being deleted.
	{
		target, err := svc.CreateProvisioner(admin, resource.ProvisionerInput{
			Type: driver.KubernetesType,
			Name: "cluster",
			Spec: []byte(`{"server":"https://cluster.invalid","token":"fake"}`),
		})
		check(err)
		create := func() int64 {
			set, err := svc.CreateResourceSet(admin, cid, "", 2, target.ID, member, map[string]any{"limit": 3}, nil, nil)
			check(err)
			return set.ID
		}
		name := func(id int64) string {
			var spec struct{ Name string }
			check(json.Unmarshal(get(id).Spec, &spec))
			return spec.Name
		}
		first, second := create(), create()
		a := acquire(bob, first)
		check(svc.ReleaseGrant(bob, cid, a.ID, false))
		b := acquire(bob, second)
		c := acquire(bob, second)
		const base = "cs-t-alpha-s-student2"
		if name(a.ID) != base || name(b.ID) != base+"-2" || name(c.ID) != base+"-3" {
			t.Fatal(name(a.ID), name(b.ID), name(c.ID))
		}
		check(svc.ReleaseGrant(bob, cid, b.ID, false))
		check(st.DeleteResource(ctx, b.ID))
		d := acquire(bob, first)
		if name(d.ID) != base+"-2" {
			t.Fatal(name(d.ID))
		}
		renamed := "dragons"
		_, err = svc.UpdateTeam(admin, team.ID, course.UpdateTeamInput{Name: &renamed})
		check(err)
		if name(d.ID) != base+"-2" || name(acquire(bob, second).ID) != "cs-t-dragons-s-student2" {
			t.Fatal("rename changed existing grant or did not affect new grant")
		}
	}
}
