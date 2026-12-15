package parser

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestHeaderCRC(t *testing.T) {
	for _, tc := range []struct {
		name  string
		line  string
		first bool
		want  uint16
		ok    bool
	}{
		{"the FTS-5000 header", ";A FidoNet Nodelist for Friday, October 3, 1986 -- Day number 276 : 20179", true, 20179, true},
		{"no space round the colon", ";A Nodelist for Friday, January 2, 2026 -- Day number 002:00007", true, 7, true},
		{"free text with colons of its own", ";A Net 999: Nodelist for 2026 -- Day number 002 : 65535", true, 65535, true},
		{"a number too large for a CRC", ";A Nodelist -- Day number 002 : 65536", true, 0, false},
		{"nothing after the colon", ";A Nodelist -- Day number 002 :", true, 0, false},
		{"not a number after the colon", ";A Nodelist for Friday: the first", true, 0, false},
		{"no colon at all", ";A Nodelist for Friday", true, 0, false},
		{"hexadecimal is not read", ";A Nodelist -- Day number 002 : 4ED3", true, 0, false},

		{"a later comment's colon is not a CRC", ";S Mail hour is 02:30", false, 0, false},
		{"the same line as the first one is", ";S Mail hour is 02:30", true, 30, true},

		{"spelled out with a dash", ";S This list has CRC-20179 today", false, 20179, true},
		{"spelled out without", ";S CRC20179", false, 20179, true},
		{"spelled out, on the first line too", ";A Nodelist for Friday CRC-00042", true, 42, true},
		{"the word alone", ";S CRC errors are reported to the coordinator", false, 0, false},
		{"hexadecimal after the word", ";S CRC-4ED3", false, 0, false},
	} {
		got, ok := headerCRC(tc.line, tc.first)
		if got != tc.want || ok != tc.ok {
			t.Errorf("%s: headerCRC(%q, %v) = %d, %v; want %d, %v", tc.name, tc.line, tc.first, got, ok, tc.want, tc.ok)
		}
	}
}

// The header's number reaches the parse result, a colon further down does
// not replace it, and the line it stands on still gives the list its date.
// The file is named for another day than its header states, so a parser
// that dropped the header after taking the CRC from it would date the list
// by the name and be caught.
func TestParseFileReportsTheDeclaredCRC(t *testing.T) {
	const list = ";A FidoNet Nodelist for Friday, January 2, 2026 -- Day number 002 : 12345\r\n" +
		";S Zone mail hour is 02:30\r\n" +
		"Zone,999,Test_Zone,Nowhere,Sysop_One,-Unpublished-,300,CM,IBN:host.example.org\r\n" +
		",1,Test_Node,Nowhere,Sysop_Two,-Unpublished-,300,CM\r\n"
	path := filepath.Join(t.TempDir(), "NODELIST.040")
	if err := os.WriteFile(path, []byte(list), 0o644); err != nil {
		t.Fatal(err)
	}
	result, err := New(false).ParseFileWithCRC(path)
	if err != nil {
		t.Fatal(err)
	}
	if result.FileCRC != 12345 {
		t.Errorf("FileCRC = %d, want 12345", result.FileCRC)
	}
	want := time.Date(2026, time.January, 2, 0, 0, 0, 0, time.UTC)
	if !result.NodelistDate.Equal(want) || result.DayNumber != 2 {
		t.Errorf("list dated %s, day %d; want %s, day 2, from the header", result.NodelistDate.Format("2006-01-02"), result.DayNumber, want.Format("2006-01-02"))
	}
	if len(result.Nodes) != 2 {
		t.Fatalf("%d nodes, want 2", len(result.Nodes))
	}
	for _, n := range result.Nodes {
		if !n.NodelistDate.Equal(want) || n.DayNumber != 2 {
			t.Errorf("%d:%d/%d dated %s, day %d; want the header's date", n.Zone, n.Net, n.Node, n.NodelistDate.Format("2006-01-02"), n.DayNumber)
		}
	}
}
