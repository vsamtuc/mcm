package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/vsamtuc/mcm/pkg/course"
)

func expectCLIError(t *testing.T, cmd, want string) {
	t.Helper()
	err := run(t.Context(), strings.Fields(cmd), io.Discard, io.Discard)
	if err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("%s: got %v, want %q", cmd, err, want)
	}
}

func TestCourseSelection(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Errorf("unexpected mutation %s", r.Method)
		}
		switch r.URL.Path {
		case "/api/courses":
			fmt.Fprint(w, `[{"id":7,"code":"CS1"},{"id":8,"code":"CS2"}]`)
		case "/api/courses/7":
			fmt.Fprint(w, `{"id":7,"code":"CS1"}`)
		case "/api/courses/8":
			fmt.Fprint(w, `{"id":8,"code":"CS2"}`)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
		}
	}))
	defer server.Close()
	testContexts(t, server.URL)
	seedCredential(t, "prod", "alice", false)
	expectCLIError(t, "course get 7", "--course")
	expectCLIError(t, "--course 7 course get", "--course")
	expectCLIError(t, "--course cs1 course get", "unknown course")
	invokeCLI(t, "config", "set-course", "CS1")
	invokeCLI(t, "--context", "alias", "config", "set-course", "CS2")
	if !strings.Contains(invokeCLI(t, "--json", "config", "get-contexts"), `"course":"CS2"`) {
		t.Fatal("missing saved course")
	}
	check := func(expected string, flags ...string) {
		t.Helper()
		if out := invokeCLI(t, append(flags, "course", "get")...); !strings.Contains(out, expected) {
			t.Fatalf("expected %s, got %s", expected, out)
		}
	}
	check("CS1")
	expectCLIError(t, "--course= course get", "nonempty")
	check("CS2", "--context", "alias")
	t.Setenv("MCM_COURSE", "CS2")
	check("CS2")
	check("CS1", "--course", "CS1")
	check("CS2")
	t.Setenv("MCM_COURSE", "")
	check("CS1")
	expectCLIError(t, "course get 7", "invalid")
	expectCLIError(t, "course delete 7 --yes", "deletion")
	expectCLIError(t, "config set-course 7", "course code")
	invokeCLI(t, "config", "set-course", "--clear")
	expectCLIError(t, "course get", "--course")
	check("CS2", "--context", "alias")
}

func TestStudentTeamSelection(t *testing.T) {
	for _, tc := range []struct {
		cmd         string
		roles       []string
		invitations int
		wantID      int64
		failure     string
	}{
		{"get", []string{"student"}, 1, 0, ""},
		{"cancel 5", []string{"student"}, 1, 13, ""},
		{"unready", []string{"student"}, 1, 13, ""},
		{"accept", []string{"student"}, 1, 12, ""},
		{"decline", []string{"student"}, 0, 0, "no pending invitation"},
		{"accept", []string{"student"}, 2, 0, "multiple teams"},
		{"accept team-1", []string{"student"}, 2, 11, ""},
		{"decline TEAM-0", []string{"student"}, 2, 12, ""},
		{"accept mine", []string{"student"}, 1, 0, "no pending invitation"},
		{"accept unknown", []string{"student"}, 1, 0, "no pending invitation"},
		{"decline 12", []string{"student"}, 2, 12, ""},
		{"ready", []string{"student", "professor"}, 1, 0, "specify a team"},
		{"get", []string{"admin", "student"}, 1, 0, "specify a team"},
	} {
		t.Run(tc.cmd, func(t *testing.T) {
			changes := make(chan course.TeamChange, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/courses":
					fmt.Fprint(w, `[{"id":9,"code":"Lab"}]`)
				case "/api/me":
					json.NewEncoder(w).Encode(map[string]any{"academic_id": 3, "roles": tc.roles})
				case "/api/courses/9/teams":
					if r.Method == "POST" {
						var change course.TeamChange
						if err := json.NewDecoder(r.Body).Decode(&change); err != nil {
							t.Error(err)
						}
						changes <- change
						fmt.Fprint(w, `{}`)
						return
					}
					var teams []course.Team
					for i := range tc.invitations {
						teams = append(teams, course.Team{ID: 12 - int64(i), Name: fmt.Sprintf("team-%d", i), Status: course.Forming, Invitations: []int64{3}})
					}
					teams = append(teams, course.Team{ID: 13, Name: "mine", Status: course.Forming, Members: []int64{3}})
					json.NewEncoder(w).Encode(teams)
				default:
					t.Errorf("unexpected request %s", r.URL.Path)
				}
			}))
			defer server.Close()
			t.Setenv("MCM_TOKEN", "test")
			t.Setenv("MCM_DEV_USER", "")
			t.Setenv("MCM_URL", server.URL)
			t.Setenv("MCM_COURSE", "Lab")
			if tc.failure != "" {
				expectCLIError(t, "team "+tc.cmd, tc.failure)
			} else {
				out := invokeCLI(t, strings.Fields("team "+tc.cmd)...)
				if tc.cmd == "get" && (!strings.Contains(out, "mine") || !strings.Contains(out, "Lab")) {
					t.Fatal(out)
				}
			}
			if tc.wantID == 0 {
				if len(changes) != 0 {
					t.Fatal("unexpected mutation")
				}
			} else if len(changes) != 1 || (<-changes).TeamID != tc.wantID {
				t.Fatal("wrong team selected")
			}
		})
	}
}
