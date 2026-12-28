package keycloak

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestBackchannelHost(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != "login.example" {
			t.Errorf("Host %q", r.Host)
		}
		http.Redirect(w, r, "http://other.example/", http.StatusFound)
	}))
	defer server.Close()
	c, err := BackchannelClient(server.URL+"/realms/mcm", "http://login.example/realms/mcm")
	if err != nil {
		t.Fatal(err)
	}
	res, err := c.Get(server.URL + "/admin/realms/mcm/users")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusFound {
		t.Fatal("unexpected redirect handling")
	}
}
