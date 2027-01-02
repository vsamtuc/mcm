package service

import (
	"context"
	"slices"

	"github.com/vsamtuc/mcm/pkg/auth"
	"github.com/vsamtuc/mcm/pkg/course"
)

// CourseDirectory exposes only academic IDs and usernames to course managers.
// The full profile lists remain admin-only.
func (s *Service) CourseDirectory(ctx context.Context, cid int64) (course.Directory, error) {
	if err := s.requireCourseManager(ctx, cid); err != nil {
		return course.Directory{}, err
	}
	students, err := s.store.ListStudents(ctx)
	if err != nil {
		return course.Directory{}, err
	}
	professors, err := s.store.ListProfessors(ctx)
	if err != nil {
		return course.Directory{}, err
	}
	d := course.Directory{Students: course.Usernames{}, Professors: course.Usernames{}}
	for _, st := range students {
		d.Students[st.ID] = st.FullName
	}
	for _, p := range professors {
		d.Professors[p.ID] = p.Name
	}
	return d, nil
}

// TeamPage returns names only for people visible in the caller's teams.
// Managers also need the roster to choose unassigned students.
func (s *Service) TeamPage(ctx context.Context, cid int64) ([]course.Team, course.Usernames, []course.RosterEntry, error) {
	teams, err := s.ListTeams(ctx, cid)
	if err != nil {
		return nil, nil, nil, err
	}
	roster, err := s.store.CourseRoster(ctx, cid)
	if err != nil {
		return nil, nil, nil, err
	}
	names := course.Usernames{}
	for _, st := range roster {
		names[st.StudentID] = st.Username
	}
	u, _ := auth.UserFrom(ctx)
	if !u.IsStudent() {
		return teams, names, roster, nil
	}
	visible := course.Usernames{}
	for _, t := range teams {
		for _, id := range slices.Concat(t.Members, t.Invitations) {
			visible[id] = names[id]
		}
	}
	return teams, visible, nil, nil
}

func (s *Service) ChangeTeamByUsername(ctx context.Context, cid int64, m course.TeamChange, username string) (course.Team, error) {
	actor, err := s.teamActor(ctx, cid)
	if err != nil {
		return course.Team{}, err
	}
	if actor != 0 {
		if m.Action != "invite" && m.Action != "cancel" {
			return course.Team{}, course.ErrForbidden
		}
		teams, err := s.store.ListTeams(ctx, cid)
		if err != nil {
			return course.Team{}, err
		}
		if !slices.ContainsFunc(teams, func(t course.Team) bool {
			return t.ID == m.TeamID && t.Status == course.Forming && slices.Contains(t.Members, actor)
		}) {
			return course.Team{}, course.ErrForbidden
		}
	}
	roster, err := s.store.CourseRoster(ctx, cid)
	if err != nil {
		return course.Team{}, err
	}
	names := course.Usernames{}
	for _, st := range roster {
		names[st.StudentID] = st.Username
	}
	id := names.Resolve(username)
	if id == 0 {
		return course.Team{}, course.ErrTeamUsername
	}
	switch m.Action {
	case "replace":
		m.ReplacementID = id
	case "add", "invite", "cancel":
		m.StudentID = id
	default:
		return course.Team{}, course.ErrTeamInput
	}
	return s.ChangeTeam(ctx, cid, m)
}
