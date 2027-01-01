package postgres

import (
	"errors"
	"testing"
	"time"

	"github.com/vsamtuc/mcm/internal/driver"
	"github.com/vsamtuc/mcm/internal/service"
	"github.com/vsamtuc/mcm/internal/store/memory"
	testpg "github.com/vsamtuc/mcm/internal/testsupport/postgres"
	"github.com/vsamtuc/mcm/pkg/application"
	"github.com/vsamtuc/mcm/pkg/auth"
	"github.com/vsamtuc/mcm/pkg/course"
	"github.com/vsamtuc/mcm/pkg/resource"
	"github.com/vsamtuc/mcm/pkg/store"
)

func TestManifests(t *testing.T) {
	t.Run("memory", func(t *testing.T) { exerciseManifest(t, memory.New()) })
	t.Run("postgres", func(t *testing.T) {
		if testing.Short() {
			t.Skip("requires PostgreSQL")
		}
		db := openDB(t, testpg.Start(t.Context(), t).ConnURI())
		applyMigrations(t, db)
		exerciseManifest(t, New(db))
	})
}

func exerciseManifest(t *testing.T, st interface {
	store.Store
	driver.Catalog
}) {
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	ctx := t.Context()
	reg, err := driver.New(driver.Demo{})
	check(err)
	defer reg.Provisioners.Close()
	check(reg.Sync(ctx, st))
	svc := service.NewWithDrivers(st, nil, reg)
	prof := auth.WithUser(ctx, auth.User{Subject: "db89a494-9be1-408e-96db-c5405e249eba", Username: "ada", Roles: []string{"professor"}})
	check(svc.EnsureProfile(prof))
	student := auth.WithUser(ctx, auth.User{Subject: "alice", Roles: []string{"student"}})
	active := false
	spec := application.CourseSpec{Code: "LAB", Title: "Lab", Term: "Spring", Deadline: time.Now().UTC().Add(time.Hour), Active: &active,
		Defaults: map[string]string{"demo": "Null"},
		Sets: map[string]application.SetSpec{
			"app":  {Class: "demo", Version: "v1", Owner: "Student", Dependencies: map[string]string{"account": "user"}},
			"user": {Class: "demo", Version: "v1", Owner: "Student", Spec: map[string]any{"prefix": "test"}},
		}}
	if _, err = svc.ImportCourse(student, spec); !errors.Is(err, course.ErrForbidden) {
		t.Fatal(err)
	}
	spec.Sets["app"].Dependencies["account"] = "app"
	if _, err = svc.ImportCourse(prof, spec); err == nil {
		t.Fatal("cycle")
	}
	spec.Sets["app"].Dependencies["account"] = "missing"
	if _, err = svc.ImportCourse(prof, spec); err == nil {
		t.Fatal("dangling dependency")
	}
	spec.Sets["app"].Dependencies["account"] = "user"
	spec.Sets["user"].Spec["limit"] = 2
	if _, err = svc.ImportCourse(prof, spec); !errors.Is(err, resource.ErrAmbiguous) {
		t.Fatal(err)
	}
	spec.Sets["user"].Spec["limit"] = 1
	// Force failure inside the transaction, after the first set has been inserted.
	past := time.Now().Add(-time.Hour)
	app := spec.Sets["app"]
	app.ExpiresAt = &past
	spec.Sets["app"] = app
	if _, err = svc.ImportCourse(prof, spec); !errors.Is(err, resource.ErrExpired) {
		t.Fatal(err)
	}
	courses, err := st.ListCourses(ctx)
	check(err)
	if len(courses) != 0 {
		t.Fatal("incomplete course visible")
	}
	app.ExpiresAt = nil
	spec.Sets["app"] = app
	c, err := svc.ImportCourse(prof, spec)
	check(err)
	if c.Active {
		t.Fatal("expected inactive course")
	}
	if _, err = svc.ExportCourse(student, c.Code); !errors.Is(err, course.ErrForbidden) {
		t.Fatal(err)
	}
	manifest, err := svc.ExportCourse(prof, c.Code)
	check(err)
	if manifest.Spec.Instructors["ada"] != "primary" || manifest.Spec.Sets["app"].Dependencies["account"] != "user" || manifest.Spec.Sets["user"].Spec["prefix"] != "test" {
		t.Fatalf("bad export: %+v", manifest)
	}
	manifest.Spec.Code = "LAB2"
	second, err := svc.ImportCourse(prof, manifest.Spec)
	check(err)
	sets, err := st.ListResourceSetsByCourse(ctx, second.ID)
	check(err)
	byName := map[string]resource.ResourceSet{}
	for _, set := range sets {
		byName[set.Name] = set
	}
	if len(sets) != 2 || byName["app"].Dependencies["account"] != byName["user"].ID || byName["user"].ID == 0 {
		t.Fatalf("bad bindings: %v", sets)
	}

	id := byName["user"].ID
	if err = svc.RenameResourceSet(prof, c.ID, id, "wrong-course"); !errors.Is(err, resource.ErrNotFound) {
		t.Fatal(err)
	}
	if err = svc.RenameResourceSet(prof, second.ID, id, "app"); !errors.Is(err, resource.ErrSetName) {
		t.Fatal(err)
	}
	check(svc.RenameResourceSet(prof, second.ID, id, "login"))
	renamed, err := svc.ExportCourse(prof, second.Code)
	check(err)
	if renamed.Spec.Sets["app"].Dependencies["account"] != "login" {
		t.Fatal("stale prerequisite name")
	}
	child, err := st.GetResourceSet(ctx, byName["app"].ID)
	check(err)
	if child.Dependencies["account"] != id {
		t.Fatal("dependency ID changed")
	}

	// Concurrent automatic names must be reserved under the course lock.
	results := make(chan error, 3)
	for range 3 {
		go func() {
			_, err := svc.CreateResourceSet(prof, second.ID, "", child.ResourceClassID, 0, resource.OwnerTypeTeam, nil, nil, nil)
			results <- err
		}()
	}
	for range 3 {
		check(<-results)
	}
	renamed, err = svc.ExportCourse(prof, second.Code)
	check(err)
	for _, key := range []string{"demo", "demo-2", "demo-3"} {
		if _, ok := renamed.Spec.Sets[key]; !ok {
			t.Errorf("missing generated name %s", key)
		}
	}
}
