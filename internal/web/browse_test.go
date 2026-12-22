package web

import (
	"bytes"
	"strings"
	"testing"

	"github.com/nodelistdb/internal/database"
	"github.com/nodelistdb/internal/storage"
)

// TestBrowseTemplateRenders verifies that the hierarchy browser template loads
// and renders cleanly at every drill-down level.
func TestBrowseTemplateRenders(t *testing.T) {
	s, err := New(nil, TemplatesFS, StaticFS)
	if err != nil {
		t.Fatalf("loading templates: %v", err)
	}

	tmpl := s.templates["browse"]
	if tmpl == nil {
		t.Fatal("browse template was not loaded")
	}

	region := 25
	cases := []struct {
		name string
		data browseData
		want string
	}{
		{
			name: "zones",
			data: browseData{
				Level: "zones", ActualDate: "2026-05-01",
				Zones: []storage.BrowseZone{{Zone: 2, NodeCount: 10, Name: "Zone 2 Coordinator"}},
			},
			want: "/browse/zone/2",
		},
		{
			name: "regions",
			data: browseData{
				Level: "regions", Zone: 2, ActualDate: "2026-05-01",
				Regions: []storage.BrowseRegion{
					{Region: 25, NodeCount: 5, Name: "RC25", Location: "United Kingdom"},
					{Region: 0, NodeCount: 2},
				},
			},
			want: "/browse/region/2/25",
		},
		{
			name: "nets",
			data: browseData{
				Level: "nets", Zone: 2, Region: 25, HasRegion: true, RegionName: "UK", ActualDate: "2026-05-01",
				Nets: []storage.BrowseNet{{Net: 250, NodeCount: 3, Name: "Host", Location: "London"}},
			},
			want: "/browse/net/2/250",
		},
		{
			name: "nodes",
			data: browseData{
				Level: "nodes", Zone: 2, Net: 250, Region: 25, HasRegion: true, ActualDate: "2026-05-01",
				Nodes: []database.Node{{
					Zone: 2, Net: 250, Node: 1, NodeType: "Node",
					SystemName: "Test_BBS", Flags: []string{"CM", "IBN"}, Region: &region,
					RawLine: ",1,Test_BBS,London,John_Doe,-Unpublished-,300,CM,XA,IBN,V34,V90C",
				}},
			},
			want: ",Test_BBS,London,John_Doe,-Unpublished-,300,CM,XA,IBN,V34,V90C",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			if err := tmpl.Execute(&buf, tc.data); err != nil {
				t.Fatalf("execute browse template: %v", err)
			}
			assertTablesWrapped(t, buf.String())
			if !strings.Contains(buf.String(), tc.want) {
				t.Errorf("rendered %s level missing %q", tc.name, tc.want)
			}
		})
	}
}

// A line of a list before the comma format is hard to tell apart, so its
// fields have columns. Later lines have them between commas, and columns
// would only repeat them.
func TestBrowseShowsFieldsOfEarlyLists(t *testing.T) {
	s, err := New(nil, TemplatesFS, StaticFS)
	if err != nil {
		t.Fatalf("loading templates: %v", err)
	}
	for _, tc := range []struct {
		date, sysop, line string
		cells             []string
		columns           bool
	}{
		{"1984-12-28", "Ann_Able", "7. Test_BBS Springfield, MO Ann Able (314)-555-0107",
			[]string{"Test BBS", "Springfield MO", "Ann Able", "1-314-555-0107"}, true},
		{"1985-02-08", "", "007     25  1200    Test_BBS        1-314-555-0107    Springfield....MO",
			[]string{"Test BBS", "Springfield MO", "<em>-</em>", "1-314-555-0107"}, true},
		{"1986-10-03", "Ann_Able", ",7,Test_BBS,Springfield_MO,Ann_Able,1-314-555-0107,1200,", nil, false},
	} {
		t.Run(tc.date, func(t *testing.T) {
			var buf bytes.Buffer
			if err := s.templates["browse"].Execute(&buf, &browseData{
				Level: "nodes", Zone: 1, Net: 1, ActualDate: tc.date,
				Nodes: []database.Node{{
					Zone: 1, Net: 1, Node: 7, NodeType: "Node", SystemName: "Test_BBS",
					Location: "Springfield_MO", SysopName: tc.sysop, Phone: "1-314-555-0107", RawLine: tc.line,
				}},
			}); err != nil {
				t.Fatal(err)
			}
			page := buf.String()
			assertTablesWrapped(t, page)
			if !strings.Contains(page, ">"+tc.line+"</td>") {
				t.Error("the line as published is missing")
			}
			if got := strings.Contains(page, ">Sysop</th>"); got != tc.columns {
				t.Errorf("columns for the fields: %t, want %t", got, tc.columns)
			}
			for _, cell := range tc.cells {
				if !strings.Contains(page, ">"+cell+"</td>") {
					t.Errorf("no cell with %q", cell)
				}
			}
			if head, body := strings.Count(page, "</th>"), strings.Count(page, "</td>"); head != body {
				t.Errorf("%d headings over %d cells", head, body)
			}
		})
	}
}
