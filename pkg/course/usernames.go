package course

import (
	"errors"
	"strings"
)

var ErrTeamUsername = errors.New("enter the username of one student enrolled in this course")

type Directory struct {
	Students, Professors Usernames
}

type Usernames map[int64]string

// Resolve rejects ambiguous names, including profiles differing only in case.
func (names Usernames) Resolve(username string) int64 {
	username = strings.TrimSpace(username)
	if username == "" {
		return 0
	}
	var match int64
	for id, name := range names {
		if strings.EqualFold(name, username) {
			if match != 0 {
				return 0
			}
			match = id
		}
	}
	return match
}
