package main

import (
	"bytes"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCompletionOffline(t *testing.T) {
	t.Setenv("MCM_URL", "invalid")
	t.Setenv("MCM_TOKEN", "unused")
	t.Setenv("MCM_DEV_USER", "unused")
	var out bytes.Buffer
	for _, args := range [][]string{
		{"completion"}, {"completion", "fish"}, {"completion", "bash", "extra"},
	} {
		if err := run(t.Context(), args, &out, io.Discard); err == nil || out.Len() != 0 {
			t.Fatalf("expected usage error and empty stdout for %v", args)
		}
	}
	if err := run(t.Context(), []string{"completion", "bash"}, &out, io.Discard); err != nil {
		t.Fatal(err)
	}
	if out.String() != bashCompletion || !strings.HasSuffix(out.String(), "\n") {
		t.Fatal("expected only the complete Bash script on stdout")
	}
}

func TestBashCompletionPaths(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("Bash unavailable")
	}
	dir := filepath.Join(t.TempDir(), "project directory")
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bin", "mcmctl"), nil, 0700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), bash, "--noprofile", "--norc")
	cmd.Dir = dir
	cmd.Env = []string{"PATH=/nonexistent"}
	cmd.Stdin = strings.NewReader(`
		set -eu
		complete -F old_completion bin/mcmctl
	` + bashCompletion + `
		for name in mcmctl ./mcmctl bin/mcmctl ./bin/mcmctl "$PWD/bin/mcmctl"; do
			spec=$(complete -p "$name")
			[[ $spec == "complete -F _mcmctl "* ]]
			COMP_WORDS=("$name" resource cr)
			COMP_CWORD=2
			_mcmctl
			[[ ${COMPREPLY[*]} == create-set ]]
		done
	`)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("path registration: %v, %s", err, out)
	}
}

func TestBashCompletion(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("Bash unavailable")
	}
	dir := t.TempDir()
	var script bytes.Buffer
	if err := run(t.Context(), []string{"completion", "bash"}, &script, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "completion.bash"), script.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "lab spec.yaml"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	// Supply the current (possibly empty) word as the final argument.
	const invoke = `
		set -eu
		source ./completion.bash
		complete -p mcmctl >/dev/null
		COMP_WORDS=(mcmctl "$@")
		COMP_CWORD=$#
		_mcmctl
		printf '%s\n' "${COMPREPLY[@]}"
	`
	for _, tc := range []struct{ line, want string }{
		{"co", "completion\nconfig\ncourse"},
		{"completion ", "bash"},
		{"--url ", ""},
		{"--url http : //localhost : 8080 --json course ex", "export"},
		{"--url = https : //example.org res", "resource"},
		{"login --device --", "--offline\n--context\n--issuer\n--client-id"},
		{"--context dev config ", "get-contexts\nuse-context"},
		{"login --offline --d", "--device"},
		{"version --s", "--server"},
		{"course update ", ""},
		{"course update 5 --team-lock ", "none"},
		{"course create --team-policy a", "approval"},
		{"course create --team-policy = ap", "approval"},
		{"course update 5 --team-lock = n", "none"},
		{"course create --password --p", ""},
		{"course create --title ", ""},
		{"course password 3 --", "--show\n--password-stdin\n--clear"},
		{"instructor add 1 4 a", "assistant"},
		{"team list 1 --status f", "forming\nfinalized"},
		{"team release 1 2 3 --yes ", "--cascade"},
		{"resource release 1 2 --cascade ", "--yes"},
		{"resource schema 2 s", "set\nstatus\nsecrets"},
		{"resource create-set 1 2 --owner stu", "student\nstudent-in-team"},
		{"resource create-set 1 2 --depends account = 7 --d", "--depends"},
		{"resource create-set 1 2 --limit 2 --l", ""},
		{"resource create-set 1 2 --spec lab", "lab spec.yaml"},
		{"provisioner update 2 --spec lab", "lab spec.yaml"},
		{"import lab", "lab spec.yaml"},
		{"user grant id s", "student"},
		{"user revoke id s", ""},
		{"roster list 2 ", "--unassigned"},
		{"enroll 3 ", "--password-stdin"},
		{"token ", ""},
	} {
		t.Run(tc.line, func(t *testing.T) {
			args := []string{"--noprofile", "--norc", "-c", invoke, "bash"}
			cmd := exec.CommandContext(t.Context(), bash, append(args, strings.Split(tc.line, " ")...)...)
			cmd.Dir = dir
			cmd.Env = []string{"PATH=/nonexistent"}
			got, err := cmd.CombinedOutput()
			if err != nil || string(got) != tc.want+"\n" {
				t.Fatalf("completion: %v, got %q, want %q", err, got, tc.want)
			}
		})
	}
}
