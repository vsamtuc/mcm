package document

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestDocumentRoundTrip(t *testing.T) {
	raw, err := JSON([]byte("rules:\n  - apiGroups: ['']\n    verbs: [get, list]\nlimit: 1\nactive: false\ndeadline: 2030-01-02T03:04:05Z\n"))
	if err != nil {
		t.Fatal(err)
	}
	converted, err := YAML(raw)
	if err != nil {
		t.Fatal(err)
	}
	again, err := JSON(converted)
	if err != nil {
		t.Fatal(err)
	}
	var got, want any
	if json.Unmarshal(again, &got) != nil || json.Unmarshal(raw, &want) != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("%s != %s", again, raw)
	}
	for _, bad := range []string{"", "[]", "1: test", "x: &x [*x]", "x: 1\nx: 2", `{"x":1,"x":2}`, "x: 1\n---\nx: 2", "x: !secret foo", "a: .inf"} {
		if _, err := JSON([]byte(bad)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}
