package service

import (
	"context"
	"slices"
	"strings"

	"github.com/vsamtuc/mcm/pkg/auth"
	"github.com/vsamtuc/mcm/pkg/course"
)

func (s *Service) teamActor(ctx context.Context, cid int64) (int64, error) {
	u, ok := auth.UserFrom(ctx)
	if !ok {
		return 0, course.ErrUnauthenticated
	}
	if u.IsStudent() {
		id, err := s.currentStudent(ctx)
		if err != nil {
			return 0, err
		}
		return id, s.requireEnrollment(ctx, cid, id)
	}
	return 0, s.requireCourseManager(ctx, cid)
}

func (s *Service) ListTeams(ctx context.Context, cid int64) ([]course.Team, error) {
	actor, err := s.teamActor(ctx, cid)
	if err != nil {
		return nil, err
	}
	teams, err := s.store.ListTeams(ctx, cid)
	if err != nil {
		return teams, err
	}
	visible := make([]course.Team, 0)
	for _, t := range teams {
		if actor == 0 {
			visible = append(visible, t)
			continue
		}
		if t.Status == course.Disbanded {
			continue
		}
		if slices.Contains(t.Members, actor) {
			visible = append(visible, t)
		} else if slices.Contains(t.Invitations, actor) {
			t.Members = nil
			t.Ready = nil
			t.Invitations = []int64{actor}
			visible = append(visible, t)
		}
	}
	return visible, s.teamResources(ctx, cid, visible)
}

func (s *Service) ChangeTeam(ctx context.Context, cid int64, m course.TeamChange) (course.Team, error) {
	actor, err := s.teamActor(ctx, cid)
	if err != nil {
		return course.Team{}, err
	}
	if m.Action == "acquire" || m.Action == "release" {
		return s.changeTeamResource(ctx, cid, actor, m)
	}
	m.Name = strings.TrimSpace(m.Name)
	team, err := s.store.ApplyTeamChange(ctx, cid, actor, m)
	if err == nil && actor != 0 && !slices.Contains(team.Members, actor) {
		team.Members = nil
		team.Ready = nil
		team.Invitations = nil
	}
	return team, err
}

func (s *Service) CreateTeam(ctx context.Context, in course.CreateTeamInput) (course.Team, error) {
	return s.ChangeTeam(ctx, in.CourseID, course.TeamChange{Action: "create", Name: in.Name})
}

func (s *Service) manageTeam(ctx context.Context, m course.TeamChange) (course.Team, error) {
	team, err := s.store.GetTeam(ctx, m.TeamID)
	if err != nil {
		return course.Team{}, err
	}
	return s.ChangeTeam(ctx, team.CourseID, m)
}

func (s *Service) UpdateTeam(ctx context.Context, id int64, in course.UpdateTeamInput) (course.Team, error) {
	if in.Name == nil || in.Status != nil {
		return course.Team{}, course.ErrTeamInput
	}
	return s.manageTeam(ctx, course.TeamChange{Action: "rename", TeamID: id, Name: *in.Name})
}

func (s *Service) DeleteTeam(ctx context.Context, id int64) error {
	_, err := s.manageTeam(ctx, course.TeamChange{Action: "disband", TeamID: id})
	return err
}

func (s *Service) TeamAddMember(ctx context.Context, id, sid int64) (course.Team, error) {
	return s.manageTeam(ctx, course.TeamChange{Action: "add", TeamID: id, StudentID: sid})
}

func (s *Service) TeamRemoveMember(ctx context.Context, id, sid int64) (course.Team, error) {
	return s.manageTeam(ctx, course.TeamChange{Action: "remove", TeamID: id, StudentID: sid})
}
