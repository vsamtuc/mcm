package resource

import (
	"strings"
	"testing"

	"github.com/vsamtuc/mcm/pkg/naming"
)

func TestSetNames(t *testing.T) {
	for class, want := range map[string]string{
		"kubernetes-namespace": "namespace", "kubernetes-credentials": "user-certificate",
		"kubernetes-role": "k8s-role", "kubernetes-rolebinding": "k8s-rolebinding",
		"Demo": "demo", "42 Lab": "set-42-lab", "!": "set",
	} {
		c := ResourceClass{Name: class}
		if got := c.DefaultSetName(); got != want {
			t.Errorf("%s: got %s want %s", class, got, want)
		}
	}
	class := ResourceClass{Name: strings.Repeat("a", 60) + "-xyz"}
	base := class.DefaultSetName()
	used := map[string]bool{base: true}
	second, err := class.ResolveSetName("", used)
	if err != nil || !naming.ValidLabel(second) || !strings.HasSuffix(second, "-2") {
		t.Fatal(second, err)
	}
	if _, err = class.ResolveSetName(base, used); err != ErrSetName {
		t.Fatal(err)
	}
}
