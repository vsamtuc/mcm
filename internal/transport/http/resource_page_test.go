package http

import (
	"net/url"
	"testing"

	"github.com/vsamtuc/mcm/pkg/resource"
)

func TestResourcePageLinks(t *testing.T) {
	rows := make([]grantRow, 52)
	for i := range rows {
		rows[i] = grantRow{Grant: resource.Grant{ID: int64(i + 1), SetID: 2, Phase: resource.Active}, Owner: "Student & team"}
	}
	p := resourcePageData{Filter: url.Values{"q": {"&"}, "page": {"2"}, "sort": {"id"}, "dir": {"asc"}, "set": {"2"}, "phase": {"active"}}}
	p.filterRows(rows)
	if len(p.Rows) != 25 || p.Rows[0].ID != 26 || p.Rows[24].ID != 50 || p.Matched != 52 {
		t.Fatal(p.Rows)
	}
	for link, want := range map[string]string{p.Next: "3", p.Prev: "", p.SortURL("id"): ""} {
		parsed, err := url.Parse(link)
		if err != nil {
			t.Fatal(err)
		}
		q := parsed.Query()
		if q.Get("page") != want || q.Get("phase") != "active" || q.Get("set") != "2" || q.Get("q") != "&" {
			t.Fatal(link)
		}
	}
	if p.SortURL("id") != "?dir=desc&phase=active&q=%26&set=2&sort=id" {
		t.Fatal(p.SortURL("id"))
	}
}
