package web

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nodelistdb/internal/database"
	"github.com/nodelistdb/internal/storage"
)

// searchStorage records the searches the handler runs.
type searchStorage struct {
	Storage
	sysops []string
	nodes  int
}

func (f *searchStorage) SearchNodesBySysop(_ context.Context, sysop string, _ int, _ string) ([]storage.NodeSummary, error) {
	f.sysops = append(f.sysops, sysop)
	return []storage.NodeSummary{{Zone: 1, Net: 125, Node: 111, SysopName: "Tom_Jennings"}}, nil
}

func (f *searchStorage) SearchNodesWithLifetime(context.Context, database.NodeFilter) ([]storage.NodeSummary, error) {
	f.nodes++
	return nil, nil
}

func (f *searchStorage) SearchPointsWithLifetime(context.Context, database.PointFilter) ([]storage.PointSummary, error) {
	return nil, nil
}

// TestSearchSysopLink checks that /search?sysop_name= runs the sysop search,
// and that no other GET searches anything.
func TestSearchSysopLink(t *testing.T) {
	for _, tc := range []struct {
		name, method, target, body string
		sysop                      string
		nodeSearches               int
	}{
		{name: "link", method: "GET", target: "/search?sysop_name=Tom+Jennings", sysop: "Tom Jennings"},
		{name: "form", method: "POST", target: "/search", body: "sysop_name=Tom+Jennings", sysop: "Tom Jennings"},
		{name: "plain page", method: "GET", target: "/search"},
		{name: "blank name", method: "GET", target: "/search?sysop_name=+"},
		{name: "other fields", method: "GET", target: "/search?system_name=Example"},
		{name: "root page", method: "GET", target: "/?sysop_name=Tom+Jennings"},
		{name: "head", method: "HEAD", target: "/search?sysop_name=Tom+Jennings"},
		// The form has no action, so after following a link it posts to the
		// link's own URL. What the visitor typed must win over the query.
		{name: "new name after link", method: "POST", target: "/search?sysop_name=Tom+Jennings",
			body: "sysop_name=Tim+Pozar", sysop: "Tim Pozar"},
		{name: "address after link", method: "POST", target: "/search?sysop_name=Tom+Jennings",
			body: "full_address=2:5001/100&sysop_name=", nodeSearches: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &searchStorage{}
			s, err := New(f, TemplatesFS, StaticFS)
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest(tc.method, tc.target, strings.NewReader(tc.body))
			if tc.method == "POST" {
				req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			}
			rec := httptest.NewRecorder()
			s.SearchHandler(rec, req)

			if rec.Code != 200 {
				t.Fatalf("status %d", rec.Code)
			}
			if got := strings.Join(f.sysops, ","); got != tc.sysop {
				t.Errorf("sysop search for %q, want %q", got, tc.sysop)
			}
			if f.nodes != tc.nodeSearches {
				t.Errorf("%d node searches, want %d", f.nodes, tc.nodeSearches)
			}
			if tc.sysop != "" && !strings.Contains(rec.Body.String(), "Nodes operated by "+tc.sysop) {
				t.Error("page does not show the results")
			}
			// Results lead the page only for a visitor who followed a link.
			if tc.sysop != "" {
				page := rec.Body.String()
				if n := strings.Count(page, "Nodes operated by"); n != 1 {
					t.Errorf("results shown %d times", n)
				}
				first := strings.Index(page, "Nodes operated by") < strings.Index(page, `id="full_address"`)
				if want := tc.method == "GET"; first != want {
					t.Errorf("results before the form: %v, want %v", first, want)
				}
			}
		})
	}
}
