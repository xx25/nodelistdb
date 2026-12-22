package parser

import (
	"compress/gzip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nodelistdb/internal/database"
)

// The lists here are made up in the layouts of the real ones, which are other
// people's names and numbers and stay out of the repository.

const fidolistSample = `                        FIDOLIST: HUMAN READABLE

List of Fido Based Bulletin Board Systems
Updated 23 Nov 84 by Fido 51

Please send updates,corrections or other information to:
Fido #51.

All are 24 hrs 300/1200 baud except as noted

  1  First's-Board San Francisco, CA Ann Able(415)-555-0101
  2. TWO-BBS Springfield, MO Bob  Baker         (314)-555-0102 5p - 8a WE
  5. Batie's Backyard Corvallis, OR Cy Cole     -DOWN-
 *8. Eight  New York, NY Di Dunn                (212)-555-0108 RE
 33. Thirty_Three  England Ed East              01144-635-5550
#47. Gone_Board Orange, CA Flo Fox                   -REMOVED-
                                             or (714)-555-0147
 49. Two_Lines Portland, OR Gus Gray            (503)-555-0149
                                             or (503)-555-0150
 65. See_Also St. Louis, MO Hal Hill(See also #4)(314)-555-0165 6p - 2a,RE
 99. Hidden San Francisco,CA Ida Ives -UNPUBLISHED- RE,RT 1
..      #117.Far_Off Jakarta, INDONESIA Jo Jay    011062-21-55501
*200.Ailing Grinnell, IA Kay King               (515)-555-0200 Down temp.
319. More_Hours Waterbury, CT Lou Lane          (203)-555-0119 7p - 11p
                               On Weekends 10a - 10p plus FNet Nat'l Mail
340. Two_Sysops Canton, MA Meg Moon &           (617)-555-0140
                                     Bob Linehan
341. Not_Restricted Denver, CO Ned Nash         (303)-555-0141 REMOTE

* INDICATES CHANGED ON THIS UPDATE
# INDICATES ADDITIONS ON THIS UPDATE

Please send updates, corrections, additions to Fido #51.
`

const columnsSample = `;
;Node list updated 08 Feb 85 by Fido 51
;
001     25  1200    First-Board     1-415-555-0101    San_Francisco..CA
006     25   300    Six             1-503-555-0106    Corvallis......OR
;011    25  1200    Eleven          1-714-555-0111    Cypress........CA
033    225  1200    Thirty_Three  011-44-635-55500    London....ENGLAND
099     25  1200    Hidden          -Unpublished-     San_Francisco..CA
;200    25  1200    Two_Hundred             -DOWN-    Grinnell.......IA
; Nodes in the 300 Series assigned by Fido 51 SYSOP's
321     25  1200    North           1-416-555-0121    Willowdale....ONT
;   Route-To 27
;        14,21,27,44
;Please direct all changes to this nodelist to Fido 51
`

// The numbers of nodes 1 and 7 are among those with a known area code, that
// of 357 is not.
const dialledSample = `0001  35 2400 First-Board                  CALIFORNIA555-0101 San_Francisco..CA
0007  55  300 Seven                            HAWAII555-0107 Waimea.........HI
0076  35 1200 Hidden                     !_Unpublished_Number Godfrey........IL
0117 225 1200 Far_Off                        011-62-21-555017 Jakarta.INDONESIA
0357  35 1200 Unknown_Code                        NEW555-0157 Spring_Valley..NY
4401 117  300 Abroad                         011-44-635-55501 Newbury...ENGLAND
` + "\x1a\x00\x00"

const printoutHead = "Fido BBS listing as of Friday, June 13, 1986 -- Day number 164 : 20113 -- Page 1\r\r\n" +
	"Type       Node Board's Name         Phone Number         City                      Sysop's Name         Baud Flags\r\r\n" +
	"====       ==== ============         ============         ====                      ============         ==== =====\r\r\n"

var printoutSample = "\r\r\n" + printoutHead + "\r\r\n" +
	"-- Latest Fido version is 11w --\r\r\n" +
	"REGION        1 Int'l Assn           1-314-555-0100       St Louis MO               Ann Able             2400 \r\r\n" +
	"              1 The News             1-201-555-0101       Clifton NJ                Bob Baker            2400 MO:\r\r\n" +
	"REGION       10 Calif Nevada         1-209-555-0110       CA NV                     Cy Cole              2400 WK:5p-8a\r\r\n" +
	"              6 Six                  -Unpublished-        Carmichael CA             Di Dunn               300 24 hrs\r\r\n" +
	"HOST        102 SOCALNET             1-213-555-0112       Los Angeles CA            Ed East              2400 MO: DA:12AM-7AM\r\r\n" +
	"\f" + strings.Replace(printoutHead, "Page 1", "Page 2", 1) +
	"            201 On_Page Two          1-213-555-0201       Los Angeles CA            Flo Fox              1200 *CT1/2\r\r\n" +
	"The following nodes have been excommunicated!\r\r\n" +
	" 107/26    SOMEBODY\r\r\n" +
	"     MO:        Mail Only  /\r\r\n" +
	"\fFido network index as of Friday, June 13, 1986 -- Day number 164 : 20113 -- Page 3\r\r\n" +
	"Type       Net  Network Name         Phone Number         City                      Coordinator's Name   Baud Page\r\r\n" +
	"REGION        1 Int'l Assn           1-314-555-0100       St Louis MO               Ann Able             2400    1\r\r\n" +
	"REGION       10 Calif Nevada         1-209-555-0110       CA NV                     Cy Cole              2400    1\r\r\n" +
	"HOST        102 SOCALNET             1-213-555-0112       Los Angeles CA            Ed East              2400    1\r\r\n" +
	"\f\f"

// knowSamples makes the lists above the ones known, in place of the real ones.
func knowSamples(t *testing.T) {
	t.Helper()
	real := earlyLists
	t.Cleanup(func() { earlyLists = real })
	earlyLists = map[string]int{"1984-11-23": 13, "1985-02-08": 7, "1985-05-16": 6, "1986-06-13": 6}
}

// parseEarly writes a list to the path, under a directory of its own, and
// reads it as an importer started beside the archive would.
func parseEarly(t *testing.T, path, list, domain string) (*Parser, *ParseResult, error) {
	t.Helper()
	t.Chdir(t.TempDir())
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasSuffix(path, ".gz") {
		z := gzip.NewWriter(file)
		if _, err := z.Write([]byte(list)); err != nil {
			t.Fatal(err)
		}
		if err := z.Close(); err != nil {
			t.Fatal(err)
		}
	} else if _, err := file.WriteString(list); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	p := New(false)
	p.SetDomain(domain)
	result, err := p.ParseFileWithCRC(path)
	return p, result, err
}

type earlyWant struct {
	net, node                    int
	region                       int // 0: none
	kind                         string
	name, location, sysop, phone string
	speed                        uint32
	flags                        []string
	rawEnd                       string
}

func TestEarlyLists(t *testing.T) {
	knowSamples(t)
	crlf := func(s string) string { return strings.ReplaceAll(s, "\n", "\r\n") }
	fidolist := []earlyWant{
		{1, 1, 0, "Node", "First's-Board", "San_Francisco_CA", "Ann_Able", "1-415-555-0101", 1200, nil, "(415)-555-0101"},
		{1, 2, 0, "Node", "TWO-BBS", "Springfield_MO", "Bob_Baker", "1-314-555-0102", 1200, nil, "5p - 8a WE"},
		{1, 5, 0, "Down", "Batie's_Backyard", "Corvallis_OR", "Cy_Cole", "", 1200, nil, "-DOWN-"},
		{1, 8, 0, "Node", "Eight", "New_York_NY", "Di_Dunn", "1-212-555-0108", 1200, []string{"RE"}, "RE"},
		{1, 33, 0, "Node", "Thirty_Three", "England", "Ed_East", "44-635-5550", 1200, nil, "01144-635-5550"},
		// 47 has left the net
		{1, 49, 0, "Node", "Two_Lines", "Portland_OR", "Gus_Gray", "1-503-555-0149", 1200, nil, "(503)-555-0149\nor (503)-555-0150"},
		{1, 65, 0, "Node", "See_Also", "St._Louis_MO", "Hal_Hill", "1-314-555-0165", 1200, []string{"RE"}, "6p - 2a,RE"},
		{1, 99, 0, "Pvt", "Hidden", "San_Francisco_CA", "Ida_Ives", "-Unpublished-", 1200, []string{"RE"}, "RE,RT 1"},
		{1, 117, 0, "Node", "Far_Off", "Jakarta_INDONESIA", "Jo_Jay", "62-21-55501", 1200, nil, "011062-21-55501"},
		{1, 200, 0, "Hold", "Ailing", "Grinnell_IA", "Kay_King", "1-515-555-0200", 1200, nil, "Down temp."},
		{1, 319, 0, "Node", "More_Hours", "Waterbury_CT", "Lou_Lane", "1-203-555-0119", 1200, nil, "7p - 11p\nOn Weekends 10a - 10p plus FNet Nat'l Mail"},
		{1, 340, 0, "Node", "Two_Sysops", "Canton_MA", "Meg_Moon_&_Bob_Linehan", "1-617-555-0140", 1200, nil, "\nBob Linehan"},
		{1, 341, 0, "Node", "Not_Restricted", "Denver_CO", "Ned_Nash", "1-303-555-0141", 1200, nil, "REMOTE"},
	}
	for _, tc := range []struct {
		what, path, list string
		date             string
		crc              uint16
		want             []earlyWant
	}{
		{"fidolist", "1984/nodelist.328", crlf(fidolistSample), "1984-11-23", 0, fidolist},
		{"fidolist, compressed", "1984/nodelist.328.gz", crlf(fidolistSample), "1984-11-23", 0, fidolist},
		{"fidolist, indented", "1984/nodelist.328", strings.ReplaceAll(fidolistSample, "\n", "\n        ") + "\r\n\f", "1984-11-23", 0, fidolist},
		// its own date will do: one of the real files is called nodelist.aaa
		{"columns", "nodelist.aaa", columnsSample, "1985-02-08", 0, []earlyWant{
			{1, 1, 0, "Node", "First-Board", "San_Francisco_CA", "", "1-415-555-0101", 1200, nil, "CA"},
			{1, 6, 0, "Node", "Six", "Corvallis_OR", "", "1-503-555-0106", 300, nil, "OR"},
			{1, 11, 0, "Hold", "Eleven", "Cypress_CA", "", "1-714-555-0111", 1200, nil, "CA"},
			{1, 33, 0, "Node", "Thirty_Three", "London_ENGLAND", "", "44-635-55500", 1200, nil, "ENGLAND"},
			{1, 99, 0, "Pvt", "Hidden", "San_Francisco_CA", "", "-Unpublished-", 1200, nil, "CA"},
			{1, 200, 0, "Down", "Two_Hundred", "Grinnell_IA", "", "", 1200, nil, "IA"},
			{1, 321, 0, "Node", "North", "Willowdale_ONT", "", "1-416-555-0121", 1200, nil, "ONT"},
		}},
		{"dialled", "1985/nodelist.136", dialledSample, "1985-05-16", 0, []earlyWant{
			{1, 1, 0, "Node", "First-Board", "San_Francisco_CA", "", "1-415-555-0101", 2400, nil, "CA"},
			{1, 7, 0, "Node", "Seven", "Waimea_HI", "", "1-808-555-0107", 300, nil, "HI"},
			{1, 76, 0, "Pvt", "Hidden", "Godfrey_IL", "", "-Unpublished-", 1200, nil, "IL"},
			{1, 117, 0, "Node", "Far_Off", "Jakarta_INDONESIA", "", "62-21-555017", 1200, nil, "INDONESIA"},
			{1, 357, 0, "Node", "Unknown_Code", "Spring_Valley_NY", "", "555-0157", 1200, nil, "NY"},
			{1, 4401, 0, "Node", "Abroad", "Newbury_ENGLAND", "", "44-635-55501", 300, nil, "ENGLAND"},
		}},
		{"printout", "1986/nodelist.164", printoutSample, "1986-06-13", 20113, []earlyWant{
			{1, 0, 1, "Region", "Int'l_Assn", "St_Louis_MO", "Ann_Able", "1-314-555-0100", 2400, nil, "2400"},
			{1, 1, 1, "Node", "The_News", "Clifton_NJ", "Bob_Baker", "1-201-555-0101", 2400, []string{"MO:"}, "MO:"},
			{10, 0, 10, "Region", "Calif_Nevada", "CA_NV", "Cy_Cole", "1-209-555-0110", 2400, []string{"WK:5p-8a"}, "WK:5p-8a"},
			{10, 6, 10, "Pvt", "Six", "Carmichael_CA", "Di_Dunn", "-Unpublished-", 300, []string{"24_hrs"}, "24 hrs"},
			{102, 0, 10, "Host", "SOCALNET", "Los_Angeles_CA", "Ed_East", "1-213-555-0112", 2400, []string{"MO:", "DA:12AM-7AM"}, "DA:12AM-7AM"},
			{102, 201, 10, "Node", "On_Page_Two", "Los_Angeles_CA", "Flo_Fox", "1-213-555-0201", 1200, []string{"*CT1/2"}, "*CT1/2"},
		}},
	} {
		t.Run(tc.what, func(t *testing.T) {
			p, result, err := parseEarly(t, tc.path, tc.list, "")
			if err != nil {
				t.Fatal(err)
			}
			if p.DetectedFormat != Format1984 {
				t.Errorf("format %v", p.DetectedFormat)
			}
			date, err := time.Parse(time.DateOnly, tc.date)
			if err != nil {
				t.Fatal(err)
			}
			if !result.NodelistDate.Equal(date) || result.DayNumber != date.YearDay() || result.FileCRC != tc.crc {
				t.Errorf("list of %s, day %d, checksum %d", result.NodelistDate, result.DayNumber, result.FileCRC)
			}
			if len(result.Nodes) != len(tc.want) {
				t.Fatalf("%d nodes, want %d", len(result.Nodes), len(tc.want))
			}
			for i, w := range tc.want {
				n := result.Nodes[i]
				// Rows are stored under their own date, and it is by theirs
				// that the importer knows a list it already has.
				if !n.NodelistDate.Equal(date) || n.DayNumber != date.YearDay() || n.Zone != 1 || n.Domain != database.DefaultDomain {
					t.Errorf("node %d: zone %d of %q, %s, day %d", w.node, n.Zone, n.Domain, n.NodelistDate, n.DayNumber)
				}
				got := earlyWant{n.Net, n.Node, 0, n.NodeType, n.SystemName, n.Location, n.SysopName, n.Phone, n.MaxSpeed, n.Flags, w.rawEnd}
				if n.Region != nil {
					got.region = *n.Region
				}
				flags := slices.Equal(got.flags, w.flags)
				got.flags, w.flags = nil, nil
				if !flags || !equalWant(got, w) || !strings.HasSuffix(n.RawLine, w.rawEnd) {
					t.Errorf("node %d:\n got %+v flags %q raw %q\nwant %+v", w.node, got, n.Flags, n.RawLine, tc.want[i])
				}
				if n.IsCM || n.HasInet || n.HasConflict || n.IsMO != slices.Contains(n.Flags, "MO:") {
					t.Errorf("node %d: CM %t, MO %t, Internet %t, conflict %t", w.node, n.IsCM, n.IsMO, n.HasInet, n.HasConflict)
				}
			}
		})
	}
}

func equalWant(a, b earlyWant) bool {
	return a.net == b.net && a.node == b.node && a.region == b.region && a.kind == b.kind && a.name == b.name &&
		a.location == b.location && a.sysop == b.sysop && a.phone == b.phone && a.speed == b.speed
}

// A damaged or misnamed list is refused as a whole. Part of one would be
// stored as the list of its day, and the whole one never be imported.
func TestEarlyListsRefused(t *testing.T) {
	knowSamples(t)
	alter := func(list, from, to string) string {
		if strings.Count(list, from) != 1 {
			t.Fatalf("%q is in the list %d times", from, strings.Count(list, from))
		}
		return strings.Replace(list, from, to, 1)
	}
	cut := func(list, from string) string {
		before, _, found := strings.Cut(list, from)
		if !found {
			t.Fatalf("no %q in the list", from)
		}
		return before
	}
	for _, tc := range []struct{ what, path, list, says string }{
		{"fidolist cut off", "1984/nodelist.328", cut(fidolistSample, " 99. Hidden"), "breaks off after 7 entries"},
		{"fidolist cut off in its legend", "1984/nodelist.328", cut(fidolistSample, "\nPlease send updates, corrections, additions"), "breaks off"},
		{"columns cut off", "1985/nodelist.039", cut(columnsSample, "321 "), "breaks off after 6 entries"},
		{"dialled list cut off", "1985/nodelist.136", cut(dialledSample, "4401"), "breaks off after 5 entries"},
		{"printout without its index", "1986/nodelist.164", cut(printoutSample, "\fFido network index"), "breaks off after 6 entries"},
		{"printout with half its index", "1986/nodelist.164", cut(printoutSample, "HOST        102 SOCALNET             1-213-555-0112       Los Angeles CA            Ed East              2400    1"), "its index lacks 1"},
		{"printout lacking a net of its index", "1986/nodelist.164", strings.Replace(printoutSample, "HOST        102 SOCALNET             1-213-555-0112       Los Angeles CA            Ed East              2400 MO: DA:12AM-7AM\r\r\n", "", 1), "HOST 102 is in the index and not in the list"},

		{"a line that is none", "1984/nodelist.328", strings.Replace(fidolistSample, " 99. Hidden San", "Hidden San", 1), "not a line of this list"},
		{"no state", "1984/nodelist.328", strings.Replace(fidolistSample, "Denver, CO Ned", "Denver, Ned", 1), "no state or country"},
		{"text after the end", "1984/nodelist.328", fidolistSample + "\nsomething else\n", "after the end"},
		{"columns with a line of another kind", "1985/nodelist.039", strings.Replace(columnsSample, "006     25", "006 ,  x 25", 1), "not a line of this list"},
		{"dialled list with a line of another kind", "1985/nodelist.136", strings.Replace(dialledSample, "0076  35", "0076  xx", 1), "not a line of this list"},

		// Nothing but the number of nodes tells these.
		{"fidolist without a node", "1984/nodelist.328", alter(fidolistSample, "  2. TWO-BBS Springfield, MO Bob  Baker         (314)-555-0102 5p - 8a WE\n", ""), "12 nodes, and the list of 1984-11-23 has 13"},
		{"fidolist with its first node garbled", "1984/nodelist.328", alter(fidolistSample, "  1  First's-Board San", "  x  First's-Board San"), "12 nodes"},
		{"columns with a commented-out node garbled", "1985/nodelist.039", alter(columnsSample, ";011    25  1200", ";011    25  12x0"), "6 nodes"},
		{"dialled list without its first node", "1985/nodelist.136", alter(dialledSample, "0001  35 2400 First-Board                  CALIFORNIA555-0101 San_Francisco..CA\n", ""), "5 nodes"},
		{"printout without a node", "1986/nodelist.164", alter(printoutSample, "              1 The News             1-201-555-0101       Clifton NJ                Bob Baker            2400 MO:\r\r\n", ""), "5 nodes"},
		{"printout with a node twice", "1986/nodelist.164", alter(printoutSample, "              1 The News             1-201-555-0101       Clifton NJ                Bob Baker            2400 MO:\r\r\n", "              1 The News             1-201-555-0101       Clifton NJ                Bob Baker            2400 MO:\r\r\n"+"              1 The News             1-201-555-0101       Clifton NJ                Bob Baker            2400 MO:\r\r\n"), "7 nodes"},
		{"another year in the list", "1985/nodelist.039", alter(columnsSample, "08 Feb 85", "08 Feb 84"), "no list of 1984-02-08 is known"},

		{"printout with a line shifted left", "1986/nodelist.164", alter(printoutSample, "1-201-555-0101       Clifton", "1-201-555-0101      Clifton"), "not a line of this list"},
		{"printout with a line shifted right", "1986/nodelist.164", alter(printoutSample, "1-201-555-0101       Clifton", "1-201-555-0101        Clifton"), "not a line of this list"},
		{"printout with another checksum on a page", "1986/nodelist.164", alter(printoutSample, "20113 -- Page 2", "12345 -- Page 2"), "another checksum"},

		{"another day in the name", "1984/nodelist.342", fidolistSample, "of day 328 (1984-11-23), its name says day 342"},
		{"no date", "1984/nodelist.328", strings.Replace(fidolistSample, "Updated 23 Nov 84", "Updated lately", 1), "gives no date"},
		{"dialled list of no day", "1985/nodelist.xxx", dialledSample, "1985/nodelist.136"},
		{"dialled list of another day", "1985/nodelist.137", dialledSample, "1985/nodelist.136"},
		{"dialled list of no year", "nodelist.136", dialledSample, "1985/nodelist.136"},
	} {
		t.Run(tc.what, func(t *testing.T) {
			_, result, err := parseEarly(t, tc.path, tc.list, "")
			if err == nil {
				t.Fatalf("taken, with %d nodes", len(result.Nodes))
			}
			if !strings.Contains(err.Error(), tc.says) {
				t.Errorf("error %q, want one with %q", err, tc.says)
			}
		})
	}
}

// Everything else reads as it did.
func TestEarlyReaderKeepsOutOfOtherLists(t *testing.T) {
	knowSamples(t)
	const entry = ",7,Test_Node,Nowhere,Sysop_One,-Unpublished-,300,CM\r\n"
	for _, tc := range []struct {
		what, path, list, domain string
		nodes                    int
	}{
		{"an ordinary list", "1986/nodelist.276", entry, "", 1},
		{"one with an early list in it", "1986/nodelist.276", entry + fidolistSample, "", 1},
		{"nothing", "1986/nodelist.276", "", "", 0},
		{"comments on updates", "1986/nodelist.276", ";Node list updated by the coordinator\r\n", "", 0},
		{"prose", "1986/nodelist.276", "Nothing to see here.\r\n", "", 0},
		{"another network", "1984/nodelist.328", fidolistSample, "fsxnet", 0},
		{"a large file", "1984/nodelist.328", fidolistSample + strings.Repeat(" \n", maxEarlySize/2), "", 0},
	} {
		t.Run(tc.what, func(t *testing.T) {
			p, result, err := parseEarly(t, tc.path, tc.list, tc.domain)
			if err != nil {
				t.Fatal(err)
			}
			if len(result.Nodes) != tc.nodes || p.DetectedFormat == Format1984 {
				t.Errorf("%d nodes, format %v", len(result.Nodes), p.DetectedFormat)
			}
		})
	}
}

func TestPrintoutFlags(t *testing.T) {
	for printed, want := range map[string]string{
		"":                             "",
		"RE:":                          "RE:",
		"MO: DA:12AM-7AM":              "MO:,DA:12AM-7AM",
		"11P-6P WK:":                   "11P-6P,WK:",
		"RE 7PM-9AM SUN-24hrs":         "RE,7PM-9AM_SUN-24hrs",
		"24 hrs":                       "24_hrs",
		"DA:3a-6a(mail only)":          "DA:3a-6a(mail_only)",
		"!*CT1/3:0200-1200(-1600 V21)": "!*CT1/3:0200-1200(-1600_V21)",
	} {
		if got := printoutFlags(printed); got != want {
			t.Errorf("%q: %q, want %q", printed, got, want)
		}
	}
}

func TestDialledAreaCodes(t *testing.T) {
	listed := 0
	for _, nodes := range dialledNodes {
		listed += len(nodes)
	}
	if listed != 192 || len(dialledAreaCodes) != listed {
		t.Errorf("%d nodes listed, want 192, and %d of them different: one is under two area codes", listed, len(dialledAreaCodes))
	}
}
