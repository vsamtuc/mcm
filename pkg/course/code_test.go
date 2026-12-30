package course

import (
	"testing"
	"time"
)

func TestCourseCodeValidation(t *testing.T) {
	input := CreateCourseInput{Title: "Systems", Term: "Fall 2027", AddDropDeadline: time.Now().Add(time.Hour)}
	for _, code := range []string{"CS-101", "CS 101", "1lab", "cs-"} {
		input.Code = code
		var want error
		if code != "CS-101" {
			want = errInvalidCode
		}
		if err := ValidateCreate(input); err != want {
			t.Errorf("create %q: %v", code, err)
		}
		if err := ValidateUpdate(UpdateCourseInput{Code: &code}); err != want {
			t.Errorf("rename %q: %v", code, err)
		}
	}
}
