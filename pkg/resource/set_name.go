package resource

import (
	"errors"
	"strconv"
	"strings"

	"github.com/vsamtuc/mcm/pkg/naming"
)

var ErrInvalidSetName = errors.New("set name must be an RFC 1035 label of up to 63 characters")

// DefaultSetName is also the placeholder shown before the course lock is taken.
func (class ResourceClass) DefaultSetName() string {
	switch class.Name {
	case "kubernetes-namespace":
		return "namespace"
	case "kubernetes-credentials":
		return "user-certificate"
	case "kubernetes-role":
		return "k8s-role"
	case "kubernetes-rolebinding":
		return "k8s-rolebinding"
	}
	base := naming.Component(class.Name, "set")
	if base[0] < 'a' || base[0] > 'z' {
		base = "set-" + base
	}
	return strings.TrimRight(base[:min(len(base), 63)], "-")
}

// ResolveSetName runs under the store's course lock. Explicit names are never
// changed silently, even when the previous set is still being deleted.
func (class ResourceClass) ResolveSetName(name string, used map[string]bool) (string, error) {
	if name != "" {
		if !naming.ValidLabel(name) {
			return "", ErrInvalidSetName
		}
		if used[name] {
			return "", ErrSetName
		}
		return name, nil
	}
	base := class.DefaultSetName()
	candidate := base
	for i := 2; used[candidate]; i++ {
		suffix := "-" + strconv.Itoa(i)
		candidate = strings.TrimRight(base[:min(len(base), 63-len(suffix))], "-") + suffix
	}
	return candidate, nil
}
