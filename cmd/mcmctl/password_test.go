package main

import (
	"bytes"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/vsamtuc/mcm/internal/auth/devel"
	"github.com/vsamtuc/mcm/internal/service"
	"github.com/vsamtuc/mcm/internal/store/memory"
	api "github.com/vsamtuc/mcm/internal/transport/http"
)

func TestEnrollmentPassword(t *testing.T) {
	mux, err := api.NewMux(nil, service.New(memory.New()), api.AuthConfig{DevMode: true})
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(devel.New(devel.Config{}).Wrap(mux))
	defer server.Close()
	t.Setenv("MCM_URL", server.URL)
	t.Setenv("MCM_TOKEN", "")
	call := func(role, command, input, want string, success bool) string {
		t.Helper()
		t.Setenv("MCM_DEV_USER", "sub="+role+"&username="+role+"&roles="+role)
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		_, err = w.WriteString(input)
		w.Close()
		if err != nil {
			t.Fatal(err)
		}
		saved := os.Stdin
		os.Stdin = r
		defer func() { os.Stdin = saved }()
		var out bytes.Buffer
		err = run(t.Context(), strings.Fields(command), &out, &out)
		if err != nil {
			out.WriteString(err.Error())
		}
		if strings.Contains(out.String(), "secret") && !strings.Contains(want, "secret") {
			t.Fatal("password disclosure")
		}
		if (err == nil) != success || !strings.Contains(out.String(), want) {
			t.Fatalf("%s: %v %q", command, err, out.String())
		}
		return out.String()
	}
	const create = "course create --code CS1 --title Lab --term Spring --deadline 2099-01-01T00:00:00Z"
	call("professor", create+" --password-stdin", "first-secret\n", "required", true)
	call("student", "--json course available", "", `"password_required":true`, true)
	call("student", "enroll 1", "", "--password-stdin", false)
	call("student", "enroll 1 --password-stdin", "wrong-secret\n", "403", false)
	call("student", "enroll 1 --password-stdin", "first-secret\r\n", "OK", true)
	call("professor", "course password 1 --password-stdin", "\n", "nonblank", false)
	call("professor", "course password 1 --password-stdin", "second-secret", "OK", true)
	call("student", "course mine", "", "CS1", true)
	call("student", "withdraw 1", "", "OK", true)
	call("student", "enroll 1 --password-stdin", "first-secret", "403", false)
	call("student", "course password 1 --show", "", "403", false)
	call("professor", "course password 1 --show", "", "second-secret", true)
	exported := call("professor", "course export CS1", "", "enrollment_password: second-secret", true)
	path := t.TempDir() + "/course.yaml"
	if err := os.WriteFile(path, []byte(strings.Replace(exported, "CS1", "CS2", 1)), 0600); err != nil {
		t.Fatal(err)
	}
	call("professor", "import "+path, "", "required", true)
	call("student", "enroll 2 --password-stdin", "second-secret", "OK", true)
	call("professor", "course password 1 --clear", "", "OK", true)
	call("student", "enroll 1", "", "OK", true)
}
