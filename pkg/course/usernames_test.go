package course

import "testing"

func TestResolveUsername(t *testing.T) {
	names := Usernames{1: "Ada", 2: "Bob", 3: "bob", 4: "1"}
	for input, want := range map[string]int64{" ada ": 1, "ad": 0, "Bob": 0, "1": 4, "": 0, "unknown": 0} {
		if got := names.Resolve(input); got != want {
			t.Errorf("Resolve(%q) = %d, want %d", input, got, want)
		}
	}
}
