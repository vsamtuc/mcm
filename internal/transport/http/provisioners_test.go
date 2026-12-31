package http

import (
	"encoding/json"
	"html"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/vsamtuc/mcm/internal/driver"
	"github.com/vsamtuc/mcm/internal/service"
	"github.com/vsamtuc/mcm/internal/store/memory"
	"github.com/vsamtuc/mcm/internal/testsupport/secret"
	"github.com/vsamtuc/mcm/pkg/auth"
	"github.com/vsamtuc/mcm/pkg/resource"
)

func TestLocalProvisionerSettingsRoundTrip(t *testing.T) {
	ctx := auth.WithUser(t.Context(), auth.User{Subject: "admin", Roles: []string{"admin"}})
	st := memory.New()
	registry, err := driver.New(driver.Demo{}, driver.KubernetesCredentials{})
	if err != nil {
		t.Fatal(err)
	}
	defer registry.Provisioners.Close()
	svc := service.NewWithDrivers(st, nil, registry).WithSecrets(&secret.Fake{})
	// Seed an existing local record without requiring a Kubernetes pod.
	_, err = st.CreateProvisioner(ctx, resource.ProvisionerRecord{
		Name: "local", Type: driver.LocalKubernetesType, Spec: []byte("{}"),
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = svc.CreateProvisioner(ctx, resource.ProvisionerInput{
		Name: "external", Type: driver.KubernetesType,
		Spec: []byte(`{"server":"https://external.invalid","token":"private-token"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	mux, err := NewMux(nil, svc, AuthConfig{DevMode: true})
	if err != nil {
		t.Fatal(err)
	}
	request := func(method, path, form string, status int) string {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(form))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r.WithContext(ctx))
		if w.Code != status {
			t.Fatalf("%s returned %d", path, w.Code)
		}
		body := w.Body.String()
		if strings.Contains(body, "private-token") || strings.Contains(body, "external.invalid") {
			t.Fatal("external target configuration leaked")
		}
		return body
	}
	const spec = `{"approveClientCSRs":true,"clientServer":"https://student.invalid:8443"}`
	form := url.Values{"name": {"local"}, "spec": {spec}}
	request("POST", "/provisioners/2/update", form.Encode(), 303)
	page := html.UnescapeString(request("GET", "/provisioners", "", 200))
	if !strings.Contains(page, ">"+spec+"</textarea>") {
		t.Fatal("saved settings missing from editor")
	}
	var detail resource.ProvisionerDetail
	body := request("GET", "/api/provisioners/2", "", 200)
	if json.Unmarshal([]byte(body), &detail) != nil || string(detail.Spec) != spec {
		t.Fatal("local settings missing")
	}
	if strings.Contains(request("GET", "/api/provisioners/3", "", 200), `"spec"`) {
		t.Fatal("external spec returned")
	}
}
