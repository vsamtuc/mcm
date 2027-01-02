package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vsamtuc/mcm/pkg/application"
	"github.com/vsamtuc/mcm/pkg/auth"
	"github.com/vsamtuc/mcm/pkg/course"
	"github.com/vsamtuc/mcm/pkg/resource"
)

type run struct {
	t                                 *testing.T
	home, observer, provisioner, code string
	users                             map[string]application.Dashboard
	sets                              map[string]resource.TeamSet
	namespaces                        []string
}

func preflight(t *testing.T) *run {
	r := &run{
		t:           t,
		home:        os.Getenv("MCM_HOME"),
		observer:    os.Getenv("MCM_E2E_KUBE_CONTEXT"),
		provisioner: os.Getenv("MCM_E2E_PROVISIONER"),
		users:       map[string]application.Dashboard{},
		sets:        map[string]resource.TeamSet{},
	}
	personal, err := os.UserHomeDir()
	info, statErr := os.Stat(r.home)
	if err != nil || statErr != nil || !filepath.IsAbs(r.home) || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		t.Fatal("set MCM_HOME to an absolute, private test directory (0700)")
	}
	if original, err := os.Stat(filepath.Join(personal, ".mcm")); err == nil && os.SameFile(info, original) {
		t.Fatal("refusing to use the personal CLI home")
	}
	if r.observer == "" {
		r.observer = "mcm"
	}
	var config struct {
		Contexts []struct{ Name, User, Server string }
	}
	r.cli("", &config, "config", "get-contexts")
	server := ""
	names := map[string]bool{}
	accounts := map[string]bool{}
	for _, who := range []string{"admin", "professor", "student3", "student4", "student5"} {
		user := ""
		for _, c := range config.Contexts {
			if c.Name != who {
				continue
			}
			if server == "" {
				server = c.Server
			}
			if server != c.Server {
				t.Fatal("contexts must share a server")
			}
			user = c.User
		}
		if user == "" || accounts[user] {
			t.Fatal("missing or reused credential entry for", who)
		}
		accounts[user] = true
		var d application.Dashboard
		r.cli(who, &d, "dashboard")
		u := auth.User{Roles: d.Roles}
		valid := u.IsStudent() && d.AcademicID > 0
		switch who {
		case "admin":
			valid = u.HasRole("admin")
		case "professor":
			valid = u.HasRole("professor") && !u.HasRole("admin") && d.AcademicID > 0
		}
		if !valid || d.Username == "" || names[d.Username] {
			t.Fatal("unexpected role or duplicate login for", who)
		}
		r.users[who] = d
		names[d.Username] = true
	}
	var providers []resource.ProvisionerInfo
	r.cli("admin", &providers, "provisioner", "list")
	var candidates []resource.ProvisionerInfo
	for _, p := range providers {
		if p.Type == "kubernetes-local" && (r.provisioner == "" || p.Name == r.provisioner) {
			candidates = append(candidates, p)
		}
	}
	if len(candidates) != 1 {
		t.Fatal("select one kubernetes-local provisioner by name using MCM_E2E_PROVISIONER")
	}
	r.provisioner = candidates[0].Name
	var provider struct {
		Spec struct {
			Approve bool `json:"approveClientCSRs"`
		}
	}
	r.cli("admin", &provider, "provisioner", "get", fmt.Sprint(candidates[0].ID))
	if !provider.Spec.Approve {
		t.Fatal("test provisioner requires approveClientCSRs")
	}
	var health struct{ Healthy bool }
	r.cli("admin", &health, "provisioner", "health", fmt.Sprint(candidates[0].ID))
	if !health.Healthy {
		t.Fatal("unhealthy provisioner")
	}
	r.object("namespace", "default", "", true)
	return r
}

// Suppress subprocess output even on failure. It can contain private keys.
func (r *run) command(name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = []string{}
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "MCM_") {
			cmd.Env = append(cmd.Env, e)
		}
	}
	return cmd.Output()
}

func (r *run) cli(who string, result any, args ...string) {
	r.t.Helper()
	flags := []string{"--home", r.home, "--json"}
	if who != "" {
		flags = append(flags, "--context", who)
	}
	if r.code != "" {
		flags = append(flags, "--course", r.code)
	}
	data, err := r.command("../../bin/mcmctl", append(flags, args...)...)
	if err != nil {
		r.t.Fatalf("%s mcmctl %s failed (%v). Check the context login and deployment", who, strings.Join(args, " "), err)
	}
	if result != nil && json.Unmarshal(data, result) != nil {
		r.t.Fatalf("invalid JSON from %s %s", who, args[0])
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Minute)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for", what)
		}
		time.Sleep(time.Second)
	}
}

func (r *run) grants() []resource.Grant {
	var grants []resource.Grant
	r.cli("professor", &grants, "resource", "grants")
	return grants
}

func (r *run) acquire(who, name string) resource.Grant {
	r.t.Helper()
	id := r.sets[name].ID
	var g resource.Grant
	r.cli(who, &g, "resource", "acquire", fmt.Sprint(id))
	if g.ID <= 0 || g.SetID != id {
		r.t.Fatal("unexpected grant for", name)
	}
	eventually(r.t, fmt.Sprintf("%s grant %d active", name, g.ID), func() bool {
		for _, item := range r.grants() {
			if item.ID == g.ID && item.Phase == resource.Active && !item.Releasing && item.PublicName != "" {
				g = item
				return true
			}
		}
		return false
	})
	return g
}

func (r *run) waitGone(id int64) {
	eventually(r.t, fmt.Sprintf("grant %d removed", id), func() bool {
		for _, g := range r.grants() {
			if g.ID == id {
				return false
			}
		}
		return true
	})
}

func (r *run) cleanup(id int64) {
	r.t.Log("Cleaning up course", r.code)
	var current course.Course
	r.cli("admin", &current, "course", "get")
	if current.ID != id || current.Code != r.code {
		r.t.Fatal("course identity changed, refusing cleanup")
	}
	r.cli("admin", nil, "resource", "release-all", "--yes")
	eventually(r.t, "all grants removed", func() bool { return len(r.grants()) == 0 })
	for _, ns := range r.namespaces {
		r.object("namespace", ns, "", false)
	}
	r.cli("admin", nil, "course", "delete", "--yes")
	var courses []course.Course
	r.cli("admin", &courses, "course", "list")
	for _, c := range courses {
		if c.ID == id {
			r.t.Fatal("deleted course still listed")
		}
	}
}
