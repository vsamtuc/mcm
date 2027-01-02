package e2e

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/vsamtuc/mcm/internal/driver"
	"github.com/vsamtuc/mcm/internal/service"
	"github.com/vsamtuc/mcm/internal/store/memory"
	"github.com/vsamtuc/mcm/internal/testsupport/secret"
	"github.com/vsamtuc/mcm/pkg/application"
	"github.com/vsamtuc/mcm/pkg/auth"
	"github.com/vsamtuc/mcm/pkg/resource"
)

// Validate the serialized fixture offline without requiring a pod identity.
// Import only validates the sets. It must not issue credentials or use Transit.
type fixtureFactory struct{ driver.LocalKubernetesFactory }

func (fixtureFactory) Available() bool { return true }

func TestCourseFixture(t *testing.T) {
	ctx := auth.WithUser(t.Context(), auth.User{Subject: uuid.NewString(), Username: "instructor", Roles: []string{"professor"}})
	reg, err := driver.NewWithFactories([]driver.ProvisionerFactory{driver.NullFactory{}, driver.KubernetesFactory{}, fixtureFactory{}},
		driver.Namespace{}, driver.KubernetesCredentials{}, driver.Role{}, driver.RoleBinding{})
	if err != nil {
		t.Fatal(err)
	}
	defer reg.Provisioners.Close()
	st := memory.New()
	if err = reg.Sync(ctx, st); err != nil {
		t.Fatal(err)
	}
	_, err = st.CreateProvisioner(ctx, resource.ProvisionerRecord{Name: "test", Type: driver.LocalKubernetesType, Spec: json.RawMessage(`{"approveClientCSRs":true}`)})
	if err != nil {
		t.Fatal(err)
	}
	svc := service.NewWithDrivers(st, nil, reg).WithSecrets(&secret.Fake{})
	if err = svc.EnsureProfile(ctx); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(manifest("e2e123", "test", time.Now().UTC().Add(time.Hour)))
	if err != nil {
		t.Fatal(err)
	}
	var fixture application.CourseManifest
	if err = json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.ImportCourse(ctx, fixture.Spec); err != nil {
		t.Fatal(err)
	}
}
