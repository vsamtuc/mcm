package course

import (
	"crypto/subtle"
	"errors"
	"strings"
	"unicode"
)

const EnrollmentPasswordCode = "enrollment_password_required"
const MaxPasswordBytes = 256

var ErrEnrollmentPassword = errors.New("current enrollment password required")

// An empty password explicitly disables the enrollment restriction.
func ValidateEnrollmentPassword(password string) error {
	if password == "" {
		return nil
	}
	if len(password) > MaxPasswordBytes || strings.TrimSpace(password) == "" || strings.ContainsFunc(password, unicode.IsControl) {
		return errors.New("use a nonblank enrollment password of at most 256 bytes without control characters")
	}
	return nil
}

// CheckEnrollmentPassword runs under the same course lock as enrollment.
func CheckEnrollmentPassword(current, supplied string) error {
	if current != "" && subtle.ConstantTimeCompare([]byte(current), []byte(supplied)) != 1 {
		return ErrEnrollmentPassword
	}
	return nil
}
