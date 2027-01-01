package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/vsamtuc/mcm/pkg/course"
	"golang.org/x/term"
)

// Keep passwords out of command arguments, configuration and saved sessions.
func (c *cli) readPassword(stdin bool) (string, error) {
	var raw []byte
	var err error
	if term.IsTerminal(int(os.Stdin.Fd())) {
		fmt.Fprint(c.diagnostics, "Course enrollment password: ")
		raw, err = term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(c.diagnostics)
	} else if stdin {
		raw, err = io.ReadAll(io.LimitReader(os.Stdin, course.MaxPasswordBytes+3))
	} else {
		return "", errors.New("enrollment password required, use --password-stdin without a terminal")
	}
	if err != nil {
		return "", err
	}
	password := strings.TrimSuffix(strings.TrimSuffix(string(raw), "\n"), "\r")
	if password == "" {
		return "", errors.New("expected a nonblank password")
	}
	if err := course.ValidateEnrollmentPassword(password); err != nil {
		return "", err
	}
	return password, nil
}

func (c *cli) passwordRequest(path string, stdin bool) error {
	password, err := c.readPassword(stdin)
	if err != nil {
		return err
	}
	return c.request("PUT", path, map[string]string{"password": password}, nil)
}

func (c *cli) enroll(a []string) error {
	if len(a) < 1 || !number(a[0]) || len(a) > 2 || len(a) == 2 && a[1] != "--password-stdin" {
		return errors.New("usage: mcmctl enroll COURSE [--password-stdin]")
	}
	path := "/api/me/courses/" + a[0]
	if len(a) == 2 {
		return c.passwordRequest(path, true)
	}
	err := c.request("PUT", path, nil, nil)
	if !errors.Is(err, course.ErrEnrollmentPassword) {
		return err
	}
	return c.passwordRequest(path, false)
}

func (c *cli) changePassword(path string, args []string) error {
	path += "/enrollment-password"
	switch {
	case len(args) == 0:
		return c.passwordRequest(path, false)
	case len(args) == 1 && args[0] == "--password-stdin":
		return c.passwordRequest(path, true)
	case len(args) == 1 && args[0] == "--show":
		var result struct {
			Password string `json:"password"`
		}
		if err := c.do("POST", path+"/reveal", nil, &result); err != nil {
			return err
		}
		if c.json {
			return json.NewEncoder(c.out).Encode(result)
		}
		_, err := fmt.Fprintln(c.out, clean(result.Password))
		return err
	case len(args) == 1 && args[0] == "--clear":
		return c.request("DELETE", path, nil, nil)
	default:
		return errors.New("usage: mcmctl course password ID [--show | --password-stdin | --clear]")
	}
}
