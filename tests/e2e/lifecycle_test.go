package e2e

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/vsamtuc/mcm/pkg/application"
	"github.com/vsamtuc/mcm/pkg/course"
	"github.com/vsamtuc/mcm/pkg/resource"
)

var deployed = flag.Bool("deployed", false, "create a disposable course on a test deployment")

func manifest(code, provisioner string, end time.Time) application.CourseManifest {
	size := 2
	spec := application.CourseSpec{
		Code: code, Title: "MCM lifecycle " + code, Term: "E2E", Deadline: end,
		TeamPolicy: "student", MinTeamSize: &size, MaxTeamSize: &size,
		Sets: map[string]application.SetSpec{},
	}
	add := func(name, class string, owner resource.ResourceOwnerType, deps map[string]string, seed map[string]any) {
		spec.Sets[name] = application.SetSpec{Class: "kubernetes-" + class, Version: "v1", Provisioner: provisioner,
			Owner: owner, Dependencies: deps, Spec: seed, ExpiresAt: &end}
	}
	add("credentials", "credentials", "Student", nil, nil)
	for _, scope := range []struct {
		name           string
		owner, binding resource.ResourceOwnerType
	}{
		{"personal", "Student", "Student"}, {"shared", "Team", "StudentInTeam"},
	} {
		add(scope.name, "namespace", scope.owner, nil, nil)
		add(scope.name+"-role", "role", scope.owner, map[string]string{"namespace": scope.name}, map[string]any{
			"name": "pod-reader", "rules": []map[string][]string{{"apiGroups": {""}, "resources": {"pods"}, "verbs": {"list"}}},
		})
		add(scope.name+"-binding", "rolebinding", scope.binding, map[string]string{
			"role": scope.name + "-role", "credentials": "credentials",
		}, nil)
	}
	return application.CourseManifest{APIVersion: application.ManifestVersion, Kind: "Course", Spec: spec}
}

func TestDeployedLifecycle(t *testing.T) {
	if !*deployed {
		t.Skip("use make test-e2e against a dedicated test deployment")
	}
	r := preflight(t)
	r.code = "e2e" + uuid.NewString()[:10]
	t.Log("Disposable course", r.code)
	fixture := manifest(r.code, r.provisioner, time.Now().UTC().Add(time.Hour))
	data, err := json.Marshal(fixture)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "course.json")
	if err = os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	var created course.Course
	r.cli("professor", &created, "import", file)
	if created.ID <= 0 || created.Code != r.code {
		t.Fatal("unexpected imported course")
	}
	t.Cleanup(func() { r.cleanup(created.ID) })
	var sets []resource.TeamSet
	r.cli("professor", &sets, "resource", "sets")
	for _, s := range sets {
		r.sets[s.SetName] = s
	}
	for name := range fixture.Spec.Sets {
		if r.sets[name].ID <= 0 {
			t.Fatal("missing set", name)
		}
	}

	const first, second, third = "student3", "student4", "student5"
	students := []string{first, second, third}
	for _, who := range students {
		r.cli(who, nil, "enroll")
	}
	r.cli(first, nil, "team", "create", "dragons")
	r.cli(first, nil, "team", "invite", r.users[second].Username)
	r.cli(second, nil, "team", "accept", "dragons")
	r.cli(first, nil, "team", "ready")
	r.cli(second, nil, "team", "ready")
	r.checkTeam(first, second)
	if len(r.grants()) != 0 {
		t.Fatal("team formation unexpectedly granted resources")
	}

	clients := map[string]studentClient{}
	personal := map[string]string{}
	for _, who := range students {
		cred := r.acquire(who, "credentials")
		clients[who] = r.client(who, cred)
		ns := r.namespace(who, "personal")
		personal[who] = ns
		clients[who].access(t, ns, false)
		r.bind(who, "personal", ns)
		clients[who].access(t, ns, true)
	}
	for i, who := range students {
		clients[who].access(t, personal[students[(i+1)%3]], false)
	}
	shared := r.namespace(first, "shared")
	for _, who := range students {
		clients[who].access(t, shared, false)
	}
	removed := r.bind(first, "shared", shared)
	clients[first].access(t, shared, true)
	clients[second].access(t, shared, false)
	r.bind(second, "shared", shared)
	clients[second].access(t, shared, true)

	t.Log("Replacing a finalized team member")
	r.cli("professor", nil, "team", "replace", "dragons", r.users[first].Username, r.users[third].Username)
	r.checkTeam(second, third)
	r.waitGone(removed.ID)
	r.object("rolebinding", removed.PublicName, shared, false)
	clients[first].access(t, shared, false)
	clients[second].access(t, shared, true)
	clients[third].access(t, shared, false)
	for _, who := range students {
		clients[who].access(t, personal[who], true)
	}
	r.bind(third, "shared", shared)
	clients[third].access(t, shared, true)

	t.Log("Withdrawing the former team member")
	r.cli(first, nil, "withdraw")
	eventually(t, "withdrawn student's grants removed", func() bool {
		for _, g := range r.grants() {
			if g.OwnerType == "Student" && g.OwnerID == r.users[first].AcademicID {
				return false
			}
		}
		return true
	})
	r.object("namespace", personal[first], "", false)
	for _, who := range []string{second, third} {
		clients[who].access(t, shared, true)
		clients[who].access(t, personal[who], true)
	}
	r.expiry(second)
	clients[second].access(t, personal[second], true)
}

func (r *run) checkTeam(a, b string) {
	var team course.Team
	r.cli(a, &team, "team", "get")
	if team.Status != course.Finalized || len(team.Members) != 2 ||
		!slices.Contains(team.Members, r.users[a].AcademicID) || !slices.Contains(team.Members, r.users[b].AcademicID) {
		r.t.Fatal("unexpected team membership or status")
	}
}

func (r *run) expiry(who string) {
	r.t.Log("Checking worker-driven expiry")
	s := r.sets["personal"]
	spec := filepath.Join(r.t.TempDir(), "prefix.json")
	if err := os.WriteFile(spec, []byte(`{"prefix":"ttl"}`), 0600); err != nil {
		r.t.Fatal(err)
	}
	end := time.Now().UTC().Add(45 * time.Second).Truncate(time.Second)
	var created resource.TeamSet
	r.cli("professor", &created, "resource", "create-set", fmt.Sprint(s.ClassID),
		"--name", "expiring", "--owner", "student", "--provisioner", fmt.Sprint(s.ProvisionerID),
		"--expires-at", end.Format(time.RFC3339), "--spec", spec)
	r.sets["expiring"] = created
	g := r.acquire(who, "expiring")
	r.namespaces = append(r.namespaces, g.PublicName)
	r.object("namespace", g.PublicName, "", true)
	if !time.Now().Before(end) {
		r.t.Fatal("namespace was not observed before expiry")
	}
	r.waitGone(g.ID)
	if time.Now().Before(end) {
		r.t.Fatal("namespace grant expired prematurely")
	}
	r.object("namespace", g.PublicName, "", false)
}
