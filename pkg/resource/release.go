package resource

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
)

var ErrGrantsChanged = errors.New("course grants changed. Review the grants and confirm release again")

// ReleasePlan identifies the complete course inventory still awaiting a release
// request. A replacement grant invalidates confirmation even when counts match.
type ReleasePlan struct {
	Count    int    `json:"count"`
	Snapshot string `json:"snapshot"`
}

func PlanRelease(cid int64, grants []Grant) ReleasePlan {
	var ids []int64
	for _, g := range grants {
		if !g.Releasing {
			ids = append(ids, g.ID)
		}
	}
	return ReleaseSnapshot(cid, ids)
}

// ReleaseSnapshot sorts the supplied IDs in place.
func ReleaseSnapshot(cid int64, ids []int64) ReleasePlan {
	slices.Sort(ids)
	h := sha256.New()
	fmt.Fprint(h, cid, ids)
	return ReleasePlan{Count: len(ids), Snapshot: fmt.Sprintf("%x", h.Sum(nil))}
}
