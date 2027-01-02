package main

import (
	"strings"
	"testing"
)

func TestHelpOffline(t *testing.T) {
	t.Setenv("MCM_URL", "invalid")
	t.Setenv("MCM_TOKEN", "unused")
	t.Setenv("MCM_DEV_USER", "unused")
	index := invokeCLI(t, "help")
	for _, args := range [][]string{nil, {"-h"}, {"--help"}, {"--", "-h"}} {
		if invokeCLI(t, args...) != index {
			t.Fatalf("different index for %v", args)
		}
	}
	if strings.Contains(index, "mcmctl team finalize TEAM") || !strings.Contains(index, "help all") {
		t.Fatal("expected compact index with full help hint")
	}
	all := invokeCLI(t, "help", "all")
	for _, topic := range helpTopics {
		if !strings.Contains(index, topic.summary) {
			t.Errorf("missing index entry for %s", topic.name)
		}
		page := invokeCLI(t, "help", topic.name)
		if topic.name != "help" && invokeCLI(t, topic.name, "--help") != page {
			t.Errorf("inconsistent help for %s", topic.name)
		}
		for _, line := range topic.commands {
			if !strings.Contains(page, line) || !strings.Contains(all, line) {
				t.Errorf("missing %s", line)
			}
		}
	}
}

func TestFocusedHelp(t *testing.T) {
	for _, tc := range []struct{ path, want, exclude string }{
		{"team", "team finalize TEAM", "resource create-set"},
		{"team invitations", "team invitations mine", "team invite ["},
		{"team invitations list", "team invitations list [TEAM]", "team invitations mine"},
		{"resource release", "resource release GRANT", "release-all"},
		{"course create", "--team-policy", "course update"},
		{"course", "course export", "provisioner export"},
	} {
		path := strings.Fields(tc.path)
		got := invokeCLI(t, append([]string{"help"}, path...)...)
		if !strings.Contains(got, tc.want) || strings.Contains(got, tc.exclude) {
			t.Errorf("unexpected help for %s: %s", tc.path, got)
		}
		if got != invokeCLI(t, append(path, "-h")...) {
			t.Errorf("different -h output for %s", tc.path)
		}
	}
	if invokeCLI(t, "--context", "missing", "team", "finalize", "dragons", "--help") != invokeCLI(t, "help", "team", "finalize") {
		t.Fatal("operand changed help")
	}
	expectCLIError(t, "help unknown", "unknown help topic")
	expectCLIError(t, "help team final", "unknown help topic")
}
