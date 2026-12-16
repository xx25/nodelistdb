package parser

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// What this parser adds to the shared reader when it opens a file: the zone
// of entries before the first Zone line and the year of a list that does
// not name it, both from where the file lies.
func TestWhatThePathSaysAboutAList(t *testing.T) {
	const entry = ",7,Test_Node,Nowhere,Sysop_One,-Unpublished-,300,CM\r\n"
	const yearless = ";A Test Nodelist for Friday, 4 August -- Day number 216 : 20179\r\n"
	thisYear := time.Now().UTC().Year()
	for _, tc := range []struct {
		path, list string
		zone       int
		date       time.Time
		day        int
	}{
		// the zone
		{"1986/NODELIST.276", entry, 1, yearDay(1986, 276), 276},
		{"1987/NODELIST.002", entry, 2, yearDay(1987, 2), 2},
		{"2009/NODELIST.002", entry, 2, yearDay(2009, 2), 2},
		{"NODELIST.002", entry, 1, yearDay(1989, 2), 2}, // no year in the path: none of zone 2's
		// the year, for the lists whose name or header lacks it
		{"FSXNET.191", entry, 1, yearDay(thisYear, 191), 191},
		{"2024/FSXNET.191", entry, 2, yearDay(2024, 191), 191},
		{"z2-052.07", entry, 2, yearDay(2007, 52), 52},
		{"2026/NODELIST.002", yearless + entry, 2, yearDay(1989, 216), 216}, // the header counts, and is of 1989
		{"2026/LIST.TXT", entry, 2, time.Time{}, 0},
	} {
		path := filepath.Join(t.TempDir(), "lists", tc.path)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(tc.list), 0o644); err != nil {
			t.Fatal(err)
		}
		// relative, because the year is looked for in the whole path
		t.Chdir(filepath.Dir(filepath.Dir(path)))
		rel, err := filepath.Rel(filepath.Dir(filepath.Dir(path)), path)
		if err != nil {
			t.Fatal(err)
		}
		result, err := New(false).ParseFileWithCRC(rel)
		if err != nil {
			t.Fatal(err)
		}
		if n := result.Nodes[0]; n.Zone != tc.zone || n.Net != tc.zone || n.Node != 7 {
			t.Errorf("%s: %d:%d/%d, want %d:%d/7", tc.path, n.Zone, n.Net, n.Node, tc.zone, tc.zone)
		}
		if !result.NodelistDate.Equal(tc.date) || result.DayNumber != tc.day {
			t.Errorf("%s: %s, day %d; want %s, day %d", tc.path, result.NodelistDate.Format(time.DateOnly), result.DayNumber, tc.date.Format(time.DateOnly), tc.day)
		}
	}
}

func yearDay(year, day int) time.Time {
	return time.Date(year, time.January, day, 0, 0, 0, 0, time.UTC)
}
