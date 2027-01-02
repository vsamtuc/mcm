package course

import (
	"encoding/json"
	"math"
)

// SizeChange distinguishes an omitted field (keep), JSON null (inherit)
// and a number (override) on a partial team update.
type SizeChange struct {
	Set   bool
	Value *int
}

func (s *SizeChange) UnmarshalJSON(data []byte) error {
	s.Set = true
	return json.Unmarshal(data, &s.Value)
}

func (s SizeChange) MarshalJSON() ([]byte, error) { return json.Marshal(s.Value) }

func (t Team) Minimum(c Course) int {
	if t.MinTeamSize != nil {
		return *t.MinTeamSize
	}
	return c.MinTeamSize
}

func (t Team) Maximum(c Course) int {
	if t.MaxTeamSize != nil {
		return *t.MaxTeamSize
	}
	return c.MaxTeamSize
}

// Only teams still forming may be below their effective minimum.
func (t Team) validSize(c Course) bool {
	low, high := t.Minimum(c), t.Maximum(c)
	return low >= 1 && low <= high && high <= math.MaxInt32 &&
		len(t.Members) <= high && (t.Status == Forming || len(t.Members) >= low)
}

func (t Team) updateSize(c Course, m TeamChange) (Team, error) {
	previous := t.Minimum(c)
	if m.MinTeamSize.Set {
		t.MinTeamSize = m.MinTeamSize.Value
	}
	if m.MaxTeamSize.Set {
		t.MaxTeamSize = m.MaxTeamSize.Value
	}
	if !t.validSize(c) {
		return Team{}, ErrTeamSize
	}
	if t.Status != Finalized && t.Minimum(c) != previous {
		t.ResetConsent()
	}
	return t, nil
}
