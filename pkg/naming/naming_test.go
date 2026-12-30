package naming

import (
	"strings"
	"testing"
)

func TestLabels(t *testing.T) {
	for _, bad := range []string{"", "3a", "-a", "a-", "a b", "a.b", "a_b", "α", strings.Repeat("a", 64)} {
		if ValidLabel(bad) || ValidCourseCode(bad) {
			t.Errorf("accepted %q", bad)
		}
	}
	if !ValidCourseCode("CS-101") ||
		ValidLabel("CS-101") ||
		ValidCourseCode(strings.Repeat("a", 17)) ||
		!ValidLabel(strings.Repeat("a", 63)) ||
		!ValidLabel("a") {
		t.Fatal("incorrect case or length limits")
	}
}

func TestResourceName(t *testing.T) {
	user := Component("Alice.J_1", "student-7")
	if got := ResourceName("CS101", "lab1", "", user, nil); got != "cs101-lab1-s-alice-j-1" {
		t.Fatal(got)
	}
	if got := ResourceName(
		"KUBE", "",
		Component("Red Team", "team-1"),
		Component("李", "student-7"),
		nil,
	); got != "mcm-kube-t-red-team-s-student-7" {
		t.Fatal(got)
	}
	taken := map[string]bool{}
	for range 20 {
		name := ResourceName("123", "lab", strings.Repeat("x", 63), strings.Repeat("y", 255), taken)
		if !ValidLabel(name) ||
			taken[name] ||
			!strings.Contains(name, "-t-x") ||
			!strings.Contains(name, "-s-y") {
			t.Fatal(name)
		}
		taken[name] = true
	}
}
