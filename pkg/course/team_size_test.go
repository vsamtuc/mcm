package course

import (
	"errors"
	"testing"
	"time"
)

func TestTeamSizeAfterDeadline(t *testing.T) {
	now := time.Now()
	c := Course{Active: true, TeamLockDate: &now, MinTeamSize: 3, MaxTeamSize: 5}
	teams := []Team{{ID: 1, Status: Forming, Members: []int64{1, 2}}}
	two := 2
	update := TeamChange{Action: "update", TeamID: 1, MinTeamSize: SizeChange{Set: true, Value: &two}}
	result, err := update.Transition(c, teams, 0, nil, now)
	if err != nil || !result.InRange(c) || result.Maximum(c) != 5 {
		t.Fatal(result, err)
	}
	if _, err := update.Transition(c, teams, 1, map[int64]bool{1: true}, now); !errors.Is(err, ErrForbidden) {
		t.Fatal(err)
	}
	finalize := TeamChange{Action: "finalize", TeamID: 1}
	if _, err := finalize.Transition(c, []Team{result}, 0, nil, now); err != nil {
		t.Fatal(err)
	}
}

func TestTeamSizeConsent(t *testing.T) {
	c := Course{MinTeamSize: 1, MaxTeamSize: 2}
	team := Team{ID: 1, Status: Pending, Members: []int64{1, 2}, Ready: []int64{1, 2}}
	two, three := 2, 3
	update := TeamChange{Action: "update", TeamID: 1, MaxTeamSize: SizeChange{Set: true, Value: &three}}
	result, err := update.Transition(c, []Team{team}, 0, nil, time.Now())
	if err != nil || result.Status != Pending || len(result.Ready) != 2 {
		t.Fatal(result, err)
	}
	update.MinTeamSize = SizeChange{Set: true, Value: &two}
	result, err = update.Transition(c, []Team{result}, 0, nil, time.Now())
	if err != nil || result.Status != Forming || len(result.Ready) != 0 {
		t.Fatal(result, err)
	}
	add := TeamChange{Action: "add", TeamID: 1, StudentID: 3}
	if _, err := add.Transition(c, []Team{result}, 0, map[int64]bool{3: true}, time.Now()); err != nil {
		t.Fatal(err)
	}
}
