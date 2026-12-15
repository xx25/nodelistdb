package parser

import (
	"os"
	"path/filepath"
	"testing"
)

// A Zone line starts a zone outside any region: what follows belongs to
// no region until the zone's first Region line, and never to the last
// region of the zone before it.
func TestAZoneLineLeavesTheRegionOfTheZoneBefore(t *testing.T) {
	const list = ";A FidoNet Nodelist for Friday, January 2, 2026 -- Day number 002 : 12345\r\n" +
		"Zone,998,First_Zone,Nowhere,Sysop_One,-Unpublished-,300,CM\r\n" +
		",1,Zone_Node,Nowhere,Sysop_Two,-Unpublished-,300\r\n" +
		"Region,50,First_Region,Nowhere,Sysop_Three,-Unpublished-,300\r\n" +
		"Host,500,First_Net,Nowhere,Sysop_Four,-Unpublished-,300\r\n" +
		",1,Net_Node,Nowhere,Sysop_Five,-Unpublished-,300\r\n" +
		"Zone,999,Second_Zone,Elsewhere,Sysop_Six,-Unpublished-,300,CM\r\n" +
		",5,Zone_Node,Elsewhere,Sysop_Seven,-Unpublished-,300\r\n" +
		"Host,700,Net_Outside_A_Region,Elsewhere,Sysop_Eight,-Unpublished-,300\r\n" +
		",2,Net_Node,Elsewhere,Sysop_Nine,-Unpublished-,300\r\n" +
		"Region,60,Second_Region,Elsewhere,Sysop_Ten,-Unpublished-,300\r\n" +
		"Host,600,Second_Net,Elsewhere,Sysop_Eleven,-Unpublished-,300\r\n" +
		",3,Net_Node,Elsewhere,Sysop_Twelve,-Unpublished-,300\r\n"
	path := filepath.Join(t.TempDir(), "NODELIST.002")
	if err := os.WriteFile(path, []byte(list), 0o644); err != nil {
		t.Fatal(err)
	}
	result, err := New(false).ParseFileWithCRC(path)
	if err != nil {
		t.Fatal(err)
	}
	const none = -1
	want := []struct {
		zone, net, node, region int
	}{
		{998, 998, 0, none}, // the first zone's own line
		{998, 998, 1, none},
		{998, 50, 0, 50},
		{998, 500, 0, 50},
		{998, 500, 1, 50},
		{999, 999, 0, none}, // not 50
		{999, 999, 5, none},
		{999, 700, 0, none},
		{999, 700, 2, none},
		{999, 60, 0, 60},
		{999, 600, 0, 60},
		{999, 600, 3, 60},
	}
	if len(result.Nodes) != len(want) {
		t.Fatalf("%d nodes, want %d", len(result.Nodes), len(want))
	}
	for i, w := range want {
		n := result.Nodes[i]
		region := none
		if n.Region != nil {
			region = *n.Region
		}
		if n.Zone != w.zone || n.Net != w.net || n.Node != w.node || region != w.region {
			t.Errorf("entry %d: %d:%d/%d region %d; want %d:%d/%d region %d", i, n.Zone, n.Net, n.Node, region, w.zone, w.net, w.node, w.region)
		}
	}
}
