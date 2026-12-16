package parser

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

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
