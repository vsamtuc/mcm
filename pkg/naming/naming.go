// Package naming builds DNS labels for course resources.
package naming

import (
	"regexp"
	"strconv"
	"strings"
)

var (
	label       = regexp.MustCompile("^[a-z]([a-z0-9-]*[a-z0-9])?$")
	course      = regexp.MustCompile("^[A-Za-z]([A-Za-z0-9-]*[A-Za-z0-9])?$")
	unsafeChars = regexp.MustCompile("[^a-z0-9-]+")
)

func ValidLabel(s string) bool      { return len(s) <= 63 && label.MatchString(s) }
func ValidCourseCode(s string) bool { return len(s) <= 16 && course.MatchString(s) }

// Component preserves valid hyphens and handles legacy names and external usernames.
func Component(s, fallback string) string {
	s = strings.Trim(unsafeChars.ReplaceAllString(strings.ToLower(s), "-"), "-")
	if s == "" {
		return fallback
	}
	return s
}

func shorten(s string, size int) string {
	return strings.TrimRight(s[:min(len(s), size)], "-")
}

// ResourceName chooses the first available label. Team and student are normalized
// components. Omit the component that doesn't apply to the owner.
func ResourceName(code, prefix, team, student string, taken map[string]bool) string {
	base := shorten(Component(code, "course"), 16)
	if base[0] < 'a' || base[0] > 'z' || base == "kube" || strings.HasPrefix(base, "kube-") {
		base = "mcm-" + base
	}
	if prefix != "" {
		base += "-" + shorten(Component(prefix, "set"), 12)
	}
	for i := 1; ; i++ {
		suffix := ""
		if i > 1 {
			suffix = "-" + strconv.Itoa(i)
		}
		name := base
		budget := 63 - len(base) - len(suffix)
		if team != "" {
			size := budget - 3
			if student != "" {
				size -= 3
				size -= min(len(student), size/2)
			}
			name += "-t-" + shorten(team, size)
		}
		if student != "" {
			name += "-s-" + shorten(student, 63-len(name)-3-len(suffix))
		}
		name += suffix
		if !taken[name] {
			return name
		}
	}
}
