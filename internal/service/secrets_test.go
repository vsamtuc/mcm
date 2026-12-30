package service

import (
	"testing"
	"time"

	"github.com/vsamtuc/mcm/pkg/resource"
)

func TestRevealRequiresLiveGrant(t *testing.T) {
	r := resource.Resource{Phase: resource.Active, DesiredState: resource.Present, SecretsCiphertext: "opaque"}
	set := resource.ResourceSet{}
	if !canReveal(set, r) {
		t.Fatal("active grant unavailable")
	}
	past := time.Now().Add(-time.Second)
	set.ExpiresAt = &past
	if canReveal(set, r) {
		t.Fatal("expired grant visible before cleanup")
	}
	set.ExpiresAt = nil
	set.Deleting = true
	if canReveal(set, r) {
		t.Fatal("removing set still visible")
	}
	set.Deleting = false
	r.DesiredState = resource.Absent
	if canReveal(set, r) {
		t.Fatal("released grant visible")
	}
	r.DesiredState = resource.Present
	for _, phase := range []resource.Phase{resource.Pending, resource.Applying, resource.Failed, resource.Deleting} {
		r.Phase = phase
		if canReveal(set, r) {
			t.Fatal("invalid phase", phase)
		}
	}
}
