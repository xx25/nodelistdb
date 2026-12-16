package parser

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/nodelistdb/internal/database"
)

func parseFlagsForTest(t *testing.T, field string) (flags, modem []string, config database.InternetConfiguration) {
	t.Helper()
	p := New(false)
	flags, raw := p.parseFlagsWithConfig(field)
	modem = p.modemFlags(field)
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &config); err != nil {
			t.Fatalf("%s: %v in %s", field, err, raw)
		}
	}
	return flags, modem, config
}

// The specification writes V32b and V42b, and so do most nodelists. A modem
// flag is one in any letter case. The modem flags name it one way, in
// capitals; the plain flags keep what the line wrote.
func TestModemFlagsAreRecognisedInAnyCase(t *testing.T) {
	flags, modem, _ := parseFlagsForTest(t, "CM,XA,V32b,V34,V42b,Vfc,hst,PEP")
	if want := []string{"V32B", "V34", "V42B", "VFC", "HST", "PEP"}; !slices.Equal(modem, want) {
		t.Errorf("modem flags %v, want %v", modem, want)
	}
	if want := []string{"CM", "XA", "V32b", "V34", "V42b", "Vfc", "hst", "PEP"}; !slices.Equal(flags, want) {
		t.Errorf("flags %v, want %v as written", flags, want)
	}
}

// So is an Internet flag, with or without a value. It is filed under its
// upper-case name, and leaves the plain flags as its upper-case form does.
func TestInternetFlagsAreRecognisedInAnyCase(t *testing.T) {
	flags, _, config := parseFlagsForTest(t, "CM,ibn:24555,Itn,ina:host.example.org,icm,Imi:sysop@example.org,XA")
	if want := []string{"CM", "XA"}; !slices.Equal(flags, want) {
		t.Errorf("plain flags %v, want %v", flags, want)
	}
	if got := config.Protocols["IBN"]; len(got) != 1 || got[0].Port != 24555 {
		t.Errorf("IBN %+v, want one entry on port 24555", got)
	}
	if got := config.Protocols["ITN"]; len(got) != 1 || got[0].Port != 23 {
		t.Errorf("ITN %+v, want one entry on port 23", got)
	}
	if got := config.Defaults["INA"]; !slices.Equal(got, []string{"host.example.org"}) {
		t.Errorf("INA %v, want host.example.org", got)
	}
	if !slices.Equal(config.InfoFlags, []string{"ICM"}) {
		t.Errorf("information flags %v, want ICM", config.InfoFlags)
	}
	if got := config.EmailProtocols["IMI"]; len(got) != 1 || got[0].Email != "sysop@example.org" {
		t.Errorf("IMI %+v, want one entry with its address", got)
	}
	for name := range config.Protocols {
		if name != "IBN" && name != "ITN" {
			t.Errorf("protocol filed as %q", name)
		}
	}
}

// An online-time flag is the exception: the case of its letters is the half
// hour, so it is never folded into another flag's name.
func TestAnOnlineTimeFlagKeepsItsLetters(t *testing.T) {
	// T-e-l: 04:30 to 11:30. Upper-cased it would be TEL, the old name of ITN.
	flags, _, config := parseFlagsForTest(t, "Tel,TuB")
	if want := []string{"Tel", "TuB"}; !slices.Equal(flags, want) {
		t.Errorf("flags %v, want %v", flags, want)
	}
	if len(config.Protocols) != 0 {
		t.Errorf("protocols %+v, want none", config.Protocols)
	}
	// Written in capitals it is the old name, as before.
	flags, _, config = parseFlagsForTest(t, "TEL")
	if len(flags) != 0 || len(config.Protocols["ITN"]) != 1 {
		t.Errorf("TEL: flags %v, protocols %+v; want ITN", flags, config.Protocols)
	}
}

// The ISDN capability flags of FTS-5001 section 5.8 are modem flags, all of
// them and not X75 alone.
func TestISDNFlagsAreModemFlags(t *testing.T) {
	_, modem, _ := parseFlagsForTest(t, "CM,XA,V110L,V110H,V120L,V120H,X75,ISDN,MO")
	if want := []string{"V110L", "V110H", "V120L", "V120H", "X75", "ISDN"}; !slices.Equal(modem, want) {
		t.Errorf("modem flags %v, want %v", modem, want)
	}
}

// A protocol flag written with its colon and nothing after it is the bare
// flag. It used to vanish: neither a protocol nor a plain flag.
func TestAProtocolFlagWithAnEmptyValueIsTheBareFlag(t *testing.T) {
	for _, field := range []string{"CM,IBN:,ITN:,IVM:,IP:", "CM,IBN,ITN,IVM,IP"} {
		flags, _, config := parseFlagsForTest(t, field)
		if want := []string{"CM"}; !slices.Equal(flags, want) {
			t.Errorf("%s: plain flags %v, want %v", field, flags, want)
		}
		for name, port := range map[string]int{"IBN": 24554, "ITN": 23, "IVM": 3141, "IP": 0} {
			if got := config.Protocols[name]; len(got) != 1 || got[0].Port != port || got[0].Address != "" {
				t.Errorf("%s: %s %+v, want one entry, no address, port %d", field, name, got, port)
			}
		}
		if len(config.Protocols) != 4 {
			t.Errorf("%s: protocols %+v", field, config.Protocols)
		}
	}
	// With a value nothing changes.
	_, _, config := parseFlagsForTest(t, "IBN:host.example.org:24555")
	if got := config.Protocols["IBN"]; len(got) != 1 || got[0].Address != "host.example.org" || got[0].Port != 24555 {
		t.Errorf("IBN with a value: %+v", got)
	}
}

// Lists of 1987 to 1992 write Continuous Mail and Mail Only with a colon,
// some with hours after it. The flag is CM or MO all the same.
func TestCMAndMOWithAColon(t *testing.T) {
	const list = ";A FidoNet Nodelist for Friday, January 2, 2026 -- Day number 002 : 12345\r\n" +
		"Zone,999,Test_Zone,Nowhere,Sysop_One,-Unpublished-,2400,XP:,CM:\r\n" +
		",1,Mail_Only,Nowhere,Sysop_Two,-Unpublished-,2400,MO:10pm-6am\r\n" +
		",2,Both,Nowhere,Sysop_Three,-Unpublished-,2400,cm:,MO:\r\n" +
		",3,Plain,Nowhere,Sysop_Four,-Unpublished-,2400,CM,MO\r\n" +
		",4,Neither,Nowhere,Sysop_Five,-Unpublished-,2400,CMX,MOX:1,XA,ICM\r\n" +
		// Among the mail period flags, as the lists' own legend has it.
		",5,Bell_212,Nowhere,Sysop_Six,-Unpublished-,2400,#CM:XP:\r\n" +
		",6,Not_Bell_212,Nowhere,Sysop_Seven,-Unpublished-,2400,!CM:\r\n" +
		",7,A_Mail_Hour,Nowhere,Sysop_Eight,-Unpublished-,2400,#02:,#MO:,##CM\r\n"
	path := filepath.Join(t.TempDir(), "NODELIST.002")
	if err := os.WriteFile(path, []byte(list), 0o644); err != nil {
		t.Fatal(err)
	}
	result, err := New(false).ParseFileWithCRC(path)
	if err != nil {
		t.Fatal(err)
	}
	want := []struct {
		cm, mo bool
		flags  []string
	}{
		{true, false, []string{"XP:", "CM:"}},
		{false, true, []string{"MO:10pm-6am"}},
		{true, true, []string{"cm:", "MO:"}},
		{true, true, []string{"CM", "MO"}},
		{false, false, []string{"CMX", "MOX:1", "XA"}},
		{true, false, []string{"#CM:XP:"}},
		{true, false, []string{"!CM:"}},
		{false, false, []string{"#02:", "#MO:", "##CM"}},
	}
	if len(result.Nodes) != len(want) {
		t.Fatalf("%d nodes, want %d", len(result.Nodes), len(want))
	}
	for i, w := range want {
		n := result.Nodes[i]
		if n.IsCM != w.cm || n.IsMO != w.mo {
			t.Errorf("node %d %v: CM %v, MO %v; want %v, %v", n.Node, n.Flags, n.IsCM, n.IsMO, w.cm, w.mo)
		}
		if !slices.Equal(n.Flags, w.flags) {
			t.Errorf("node %d: flags %v, want %v as written", n.Node, n.Flags, w.flags)
		}
	}
}

// Points go through the same reading: CM and MO with a colon, a modem flag
// in any case.
func TestPointFlagsAreReadAsNodeFlagsAre(t *testing.T) {
	const list = ";A Test pointlist for Friday 02-Jan-2026 -- Day number 002\r\n" +
		"Boss,999:10/7\r\n" +
		",1,First_Point,Nowhere,Sysop_One,-Unpublished-,2400,cm:,V32b,V110L\r\n" +
		",2,Second_Point,Nowhere,Sysop_Two,-Unpublished-,2400,MO:10pm-6am,XA\r\n" +
		",3,Third_Point,Nowhere,Sysop_Three,-Unpublished-,2400,XA,ibn:24555\r\n" +
		",4,Fourth_Point,Nowhere,Sysop_Four,-Unpublished-,2400,XA,UNEC,UVFC\r\n"
	path := filepath.Join(t.TempDir(), "TESTPNT.002")
	if err := os.WriteFile(path, []byte(list), 0o644); err != nil {
		t.Fatal(err)
	}
	pp := NewPointlistParser(false)
	pp.ListSource = "test"
	pp.Year = 2026
	result, err := pp.ParseFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Points) != 4 {
		t.Fatalf("%d points, want 4", len(result.Points))
	}
	if fourth := result.Points[3]; !slices.Equal(fourth.Flags, []string{"XA", "U", "NEC", "VFC"}) || !slices.Equal(fourth.ModemFlags, []string{"VFC"}) {
		t.Errorf("fourth point: flags %v, modem flags %v; want the joined marker split", fourth.Flags, fourth.ModemFlags)
	}
	first, second, third := result.Points[0], result.Points[1], result.Points[2]
	if !first.IsCM || first.IsMO || !slices.Equal(first.ModemFlags, []string{"V32B", "V110L"}) {
		t.Errorf("first point: CM %v, MO %v, modem flags %v; want CM, not MO, V32B and V110L", first.IsCM, first.IsMO, first.ModemFlags)
	}
	if second.IsCM || !second.IsMO {
		t.Errorf("second point: CM %v, MO %v; want MO only", second.IsCM, second.IsMO)
	}
	if !third.HasInet || !slices.Equal(third.Flags, []string{"XA"}) {
		t.Errorf("third point: has_inet %v, flags %v; want an Internet point with XA left in the flags", third.HasInet, third.Flags)
	}
}

// BND and TEL are the names IBN and ITN replaced. With an address or a port
// they are those protocols, as the bare forms already were.
func TestTheOlderNamesOfIBNAndITNWithAValue(t *testing.T) {
	flags, _, config := parseFlagsForTest(t, "CM,BND:host.example.org,TEL:other.example.org:2323,XA")
	if want := []string{"CM", "XA"}; !slices.Equal(flags, want) {
		t.Errorf("plain flags %v, want %v", flags, want)
	}
	if got := config.Protocols["IBN"]; len(got) != 1 || got[0].Address != "host.example.org" || got[0].Port != 24554 {
		t.Errorf("BND with a host: IBN %+v", got)
	}
	if got := config.Protocols["ITN"]; len(got) != 1 || got[0].Address != "other.example.org" || got[0].Port != 2323 {
		t.Errorf("TEL with a host and a port: ITN %+v", got)
	}
	if len(config.Protocols) != 2 {
		t.Errorf("protocols %+v", config.Protocols)
	}
	// A port alone, and the bare forms.
	_, _, config = parseFlagsForTest(t, "BND:24555,TEL")
	if got := config.Protocols["IBN"]; len(got) != 1 || got[0].Port != 24555 || got[0].Address != "" {
		t.Errorf("BND with a port: IBN %+v", got)
	}
	if got := config.Protocols["ITN"]; len(got) != 1 || got[0].Port != 23 {
		t.Errorf("bare TEL: ITN %+v", got)
	}
}

func TestOlderNamesInAnyForm(t *testing.T) {
	for field, want := range map[string]map[string]int{
		"bnd:host.example.org": {"IBN": 24554},
		"BND:":                 {"IBN": 24554},
		"TEL:":                 {"ITN": 23},
		"tel":                  {"ITN": 23},
		"BND":                  {"IBN": 24554},
	} {
		flags, _, config := parseFlagsForTest(t, field)
		if len(flags) != 0 {
			t.Errorf("%s: plain flags %v, want none", field, flags)
		}
		for name, port := range want {
			if got := config.Protocols[name]; len(got) != 1 || got[0].Port != port {
				t.Errorf("%s: %s %+v, want one entry on port %d", field, name, got, port)
			}
		}
	}
}

// TCP is the name IP replaced (FTS-5001.001: "TCP -> IP"). It has the form of
// an online-time flag as well, 02:00 to 15:00; the lists that write it mean
// the Internet. Written with a small letter in the second or third place it
// is left as the online-time flag it then looks like.
func TestTCPIsTheOlderNameOfIP(t *testing.T) {
	for _, field := range []string{"CM,XA,TCP", "CM,XA,U,TCP", "CM,XA,UTCP", "CM,XA,tcp", "CM,XA,TCP:"} {
		flags, _, config := parseFlagsForTest(t, field)
		if got := config.Protocols["IP"]; len(got) != 1 || got[0].Port != 0 || got[0].Address != "" {
			t.Errorf("%s: IP %+v, want one bare entry", field, got)
		}
		if len(config.Protocols) != 1 {
			t.Errorf("%s: protocols %+v, want IP alone", field, config.Protocols)
		}
		for _, flag := range flags {
			if flag != "CM" && flag != "XA" && flag != "U" {
				t.Errorf("%s: %s left in the plain flags %v", field, flag, flags)
			}
		}
	}
	// A point that has TCP and nothing else of the Internet is an Internet
	// point, and its flags no longer show TCP as hours of the day.
	const list = ";A Test pointlist for Friday 02-Jan-2026 -- Day number 002\r\n" +
		"Boss,999:10/7\r\n" +
		",1,First_Point,Nowhere,Sysop_One,-Unpublished-,2400,MO,U,TCP\r\n"
	path := filepath.Join(t.TempDir(), "TESTPNT.002")
	if err := os.WriteFile(path, []byte(list), 0o644); err != nil {
		t.Fatal(err)
	}
	pp := NewPointlistParser(false)
	pp.ListSource = "test"
	pp.Year = 2026
	result, err := pp.ParseFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Points) != 1 || !result.Points[0].HasInet || !slices.Equal(result.Points[0].Flags, []string{"MO", "U"}) {
		t.Errorf("points %+v; want one Internet point with MO and U left in its flags", result.Points)
	}
	// With a value it is IP with that value.
	_, _, config := parseFlagsForTest(t, "TCP:host.example.org")
	if got := config.Protocols["IP"]; len(got) != 1 || got[0].Address != "host.example.org" {
		t.Errorf("TCP with a host: IP %+v", got)
	}
	// Beside a real protocol it is a marker like IP: a port written into INA
	// goes to the protocol.
	_, _, config = parseFlagsForTest(t, "TCP,IBN,INA:host.example.org:24555")
	if got := config.Protocols["IBN"]; len(got) != 1 || got[0].Port != 24555 {
		t.Errorf("TCP beside IBN: IBN %+v, want the port from INA", got)
	}
	// A port alone, as TEL has it.
	_, _, config = parseFlagsForTest(t, "TCP:2323")
	if got := config.Protocols["IP"]; len(got) != 1 || got[0].Port != 2323 || got[0].Address != "" {
		t.Errorf("TCP with a port: IP %+v", got)
	}
	// Beside a protocol with its own host it changes nothing about that one.
	_, _, config = parseFlagsForTest(t, "TCP,IBN:host.example.org")
	if got := config.Protocols["IBN"]; len(got) != 1 || got[0].Address != "host.example.org" || got[0].Port != 24554 || len(config.Protocols["IP"]) != 1 {
		t.Errorf("TCP beside IBN with a host: %+v", config.Protocols)
	}
	// Beside IP itself it is a second bare entry, as BND beside IBN is.
	_, _, config = parseFlagsForTest(t, "TCP,IP")
	if got := config.Protocols["IP"]; len(got) != 2 || len(config.Protocols) != 1 {
		t.Errorf("TCP beside IP: %+v", config.Protocols)
	}
	// TCp is an online-time flag by its letters and stays one.
	flags, _, config := parseFlagsForTest(t, "MO,TCp")
	if !slices.Equal(flags, []string{"MO", "TCp"}) || len(config.Protocols) != 0 {
		t.Errorf("TCp: flags %v, protocols %+v; want it kept as written", flags, config.Protocols)
	}
}

// IVM has a default port, 3141 (FTS-5001 section 5.9), as the other protocols
// have theirs. A port of its own replaces it.
func TestIVMHasADefaultPort(t *testing.T) {
	for field, want := range map[string]database.InternetProtocolDetail{
		"IVM":                       {Port: 3141},
		"IVM:":                      {Port: 3141},
		"IVM:host.example.org":      {Address: "host.example.org", Port: 3141},
		"IVM:2030":                  {Port: 2030},
		"IVM:host.example.org:2030": {Address: "host.example.org", Port: 2030},
		"UIVM":                      {Port: 3141},
	} {
		_, _, config := parseFlagsForTest(t, field)
		if got := config.Protocols["IVM"]; len(got) != 1 || got[0] != want {
			t.Errorf("%s: IVM %+v, want %+v", field, got, want)
		}
	}
	// A port written into INA still goes to an IVM that has none of its own.
	_, _, config := parseFlagsForTest(t, "IVM,INA:host.example.org:2030")
	if got := config.Protocols["IVM"]; len(got) != 1 || got[0].Port != 2030 {
		t.Errorf("IVM with a port in INA: %+v, want port 2030", got)
	}
	_, _, config = parseFlagsForTest(t, "IVM:2031,INA:host.example.org:2030")
	if got := config.Protocols["IVM"]; len(got) != 1 || got[0].Port != 2031 {
		t.Errorf("IVM with its own port and another in INA: %+v, want port 2031", got)
	}
	// As with IBN:24554, a default port written out cannot be told from none
	// written, and gives way to the one in INA.
	_, _, config = parseFlagsForTest(t, "IVM:3141,INA:host.example.org:2030")
	if got := config.Protocols["IVM"]; len(got) != 1 || got[0].Port != 2030 {
		t.Errorf("IVM:3141 with a port in INA: %+v, want port 2030", got)
	}
	// Two entries stay two, the bare one on the default port.
	_, _, config = parseFlagsForTest(t, "IVM,IVM:other.example.org:2030")
	want := []database.InternetProtocolDetail{{Port: 3141}, {Address: "other.example.org", Port: 2030}}
	if got := config.Protocols["IVM"]; !slices.Equal(got, want) {
		t.Errorf("a bare IVM and one with a host and a port: %+v, want %+v", got, want)
	}
}

// A port written into INA belongs to the node's one protocol. A bare IP or
// INA beside it is a marker and does not make that two.
func TestABareMarkerDoesNotKeepTheINAPortFromItsProtocol(t *testing.T) {
	for _, field := range []string{
		"INA:host.example.org:2323,ITN",
		"INA:host.example.org:2323,ITN,IP",
		"INA:host.example.org:2323,ITN,INA",
		"INA:host.example.org:2323,ITN,ip",
	} {
		_, _, config := parseFlagsForTest(t, field)
		if got := config.Protocols["ITN"]; len(got) != 1 || got[0].Port != 2323 {
			t.Errorf("%s: ITN %+v, want port 2323", field, got)
		}
		if got := config.Defaults["INA"]; !slices.Equal(got, []string{"host.example.org"}) {
			t.Errorf("%s: INA %v", field, got)
		}
	}
	// With two real protocols and no IBN the port still cannot be given to
	// either, marker or not.
	_, _, config := parseFlagsForTest(t, "INA:host.example.org:2323,ITN,IFC,IP")
	if config.Protocols["ITN"][0].Port != 23 || config.Protocols["IFC"][0].Port != 60179 {
		t.Errorf("two protocols: %+v", config.Protocols)
	}
}

// With nothing to dial but a bare IP, the port written into INA stays
// with it.
func TestTheINAPortStaysWithALoneIP(t *testing.T) {
	_, _, config := parseFlagsForTest(t, "INA:host.example.org:2323,IP")
	if got := config.Protocols["IP"]; len(got) != 1 || got[0].Port != 2323 {
		t.Errorf("IP %+v, want port 2323", got)
	}
	if got := config.Defaults["INA"]; !slices.Equal(got, []string{"host.example.org"}) {
		t.Errorf("INA %v", got)
	}
}

// The list of 1986 puts a colon after its flags and explains them itself:
// "MO: Mail Only", "XP: Node that supports the extended protocol". They are
// kept as it wrote them. XP: in particular is not today's XP, and still less
// XA, which is what it used to be rewritten into; and a flag with hours
// after it ("MO:10pm-6am") is no longer run together into "MO10pm-6am".
func TestFlagsOf1986AreKeptAsWritten(t *testing.T) {
	const list = ";A FidoNet Nodelist for Friday, October 3, 1986 -- Day number 276 : 12345\r\n" +
		// The first line decides what form the list is taken for.
		"Zone,999,Test_Zone,Nowhere,Sysop_One,-Unpublished-,2400,XP:\r\n" +
		",1,Mail_Only,Nowhere,Sysop_Two,-Unpublished-,2400,MO:10pm-6am,XP:\r\n" +
		",2,Week_Days,Nowhere,Sysop_Three,-Unpublished-,2400,WK:8p-8a,MO:XP:\r\n" +
		",3,Always,Nowhere,Sysop_Four,-Unpublished-,2400,XP:,CM:\r\n"
	path := filepath.Join(t.TempDir(), "NODELIST.276")
	if err := os.WriteFile(path, []byte(list), 0o644); err != nil {
		t.Fatal(err)
	}
	p := New(false)
	result, err := p.ParseFileWithCRC(path)
	if err != nil {
		t.Fatal(err)
	}
	if p.DetectedFormat != Format1986 {
		t.Fatalf("format %v: the fixture is meant to be taken for the 1986 form", p.DetectedFormat)
	}
	want := []struct {
		cm, mo bool
		flags  []string
	}{
		{false, false, []string{"XP:"}},
		{false, true, []string{"MO:10pm-6am", "XP:"}},
		{false, true, []string{"WK:8p-8a", "MO:XP:"}},
		{true, false, []string{"XP:", "CM:"}},
	}
	if len(result.Nodes) != len(want) {
		t.Fatalf("%d nodes, want %d", len(result.Nodes), len(want))
	}
	for i, w := range want {
		n := result.Nodes[i]
		if !slices.Equal(n.Flags, w.flags) || n.IsCM != w.cm || n.IsMO != w.mo {
			t.Errorf("node %d: flags %v, CM %v, MO %v; want %v, %v, %v", n.Node, n.Flags, n.IsCM, n.IsMO, w.flags, w.cm, w.mo)
		}
	}
}

// Older lists write the U that starts the user flags onto the first of
// them: "UNEC" is U and NEC. FTS-5001 section 6.1 says to strip it before
// looking at the flag. It comes off only from a flag that is known.
func TestTheUserFlagMarkerJoinedToAFlag(t *testing.T) {
	flags, modem, config := parseFlagsForTest(t, "CM,XA,UNEC,UVFC,UIBN:host.example.org,UUCP,UFAX,UV32t,UISDNB")
	if want := []string{"CM", "XA", "U", "NEC", "VFC", "UUCP", "UFAX", "V32t", "UISDNB"}; !slices.Equal(flags, want) {
		t.Errorf("flags %v\n     want %v", flags, want)
	}
	if want := []string{"VFC", "V32T"}; !slices.Equal(modem, want) {
		t.Errorf("modem flags %v, want %v", modem, want)
	}
	if got := config.Protocols["IBN"]; len(got) != 1 || got[0].Address != "host.example.org" {
		t.Errorf("UIBN with a host: IBN %+v", got)
	}

	// A line that has its U already does not get another.
	flags, _, _ = parseFlagsForTest(t, "CM,U,ENC,UNEC,UZEC")
	if want := []string{"CM", "U", "ENC", "NEC", "ZEC"}; !slices.Equal(flags, want) {
		t.Errorf("flags %v, want %v", flags, want)
	}
	// Also when its own U comes after the joined flag.
	flags, _, _ = parseFlagsForTest(t, "CM,XA,UNEC,U,VFC")
	if want := []string{"CM", "XA", "NEC", "U", "VFC"}; !slices.Equal(flags, want) {
		t.Errorf("flags %v, want %v", flags, want)
	}
	// Nor does one with two joined flags get two.
	flags, _, _ = parseFlagsForTest(t, "UNEC,UREC")
	if want := []string{"U", "NEC", "REC"}; !slices.Equal(flags, want) {
		t.Errorf("flags %v, want %v", flags, want)
	}
	// What is left must be a flag: these stay as they are.
	for _, token := range []string{"U", "UU", "UT", "UX", "UUCP", "UTUG", "UK12", "UV34+", "UHUB", "uNEC", "UNECX", "U:NEC"} {
		flags, modem, config = parseFlagsForTest(t, token)
		if !slices.Equal(flags, []string{token}) || len(modem) != 0 || len(config.Protocols) != 0 {
			t.Errorf("%s: flags %v, modem flags %v, protocols %v; want it kept whole", token, flags, modem, config.Protocols)
		}
	}
}

// takeMarkerOff reports whether the parser takes a marker off a token, and
// what is left.
func takeMarkerOff(p *Parser, token string) (string, bool) {
	flags := p.flagsOf(token)
	last := flags[len(flags)-1]
	return last.Text, last.Text != last.Written
}

// Which tokens the marker is taken off depends on which flags are known,
// and what is known is a table kept for other purposes too. The decisions
// are written out here, so that a change to the table that changes what
// gets stored in flags is seen for what it is.
func TestWhichJoinedMarkersAreSplit(t *testing.T) {
	p := New(false)
	for token, flag := range map[string]string{
		// roles and services of FTS-5001 section 6.2
		"UNEC": "NEC", "UREC": "REC", "UZEC": "ZEC", "UNC": "NC", "URPK": "RPK", "UENC": "ENC",
		"USDS": "SDS", "USMH": "SMH", "UNPK": "NPK", "UCDP": "CDP", "UPING": "PING",
		// modem and ISDN flags, in any letter case
		"UVFC": "VFC", "UV32T": "V32T", "UV32t": "V32t", "UZ19": "Z19", "UV34": "V34", "UH14": "H14",
		"UISDN": "ISDN", "UV110L": "V110L", "UV120H": "V120H", "UX75": "X75",
		// Internet flags, with and without a value, and the older names
		"UIBN": "IBN", "UIBN:host.example.org": "IBN:host.example.org", "UITN": "ITN", "UIP": "IP",
		"UIMI": "IMI", "UITX": "ITX", "UIEM:sysop@example.org": "IEM:sysop@example.org",
		"UTEL:2323": "TEL:2323", "UBND:host.example.org": "BND:host.example.org", "UTCP": "TCP",
		"UTel:2323": "Tel:2323", "Utcp": "tcp",
		// the rest of the table
		"UCM": "CM", "UMO": "MO", "UXA": "XA", "UCM:": "CM:",
	} {
		if got, ok := takeMarkerOff(p, token); !ok || got != flag {
			t.Errorf("%s: %q, %v; want it split into U and %s", token, got, ok, flag)
		}
	}
	for _, token := range []string{
		// flags in their own right, or not known here
		"UUCP", "UFAX", "UK12", "UHUB", "UWIN", "UGSDS", "UNSMH", "UISDNB", "UISDNC", "UV34+", "UPN30928",
		// what is left is too short to be a flag, a value alone, or one letter of the table
		"U", "UU", "UT", "UX", "UT:5", "UU:x", "U:NEC",
		// an online-time flag behind the marker is left alone: UTUG and UTDN have that form too
		"UTis", "UTUG", "UTDN",
		// known to the shared registry and not told to this parser
		"UTELNET", "UVMD", "UGUUCP", "U#17",
		// and so are TEL and TCP written as hours of the day
		"UTCp", "UTel",
		// only the capital U is the marker
		"uNEC", "NEC", "XUNEC",
	} {
		if got, ok := takeMarkerOff(p, token); ok {
			t.Errorf("%s: split into U and %s; want it kept whole", token, got)
		}
	}
}

func TestJoinedMarkerEdges(t *testing.T) {
	// A marker written in lower case is still the line's own marker.
	flags, _, _ := parseFlagsForTest(t, "CM,UNEC,u")
	if want := []string{"CM", "NEC", "u"}; !slices.Equal(flags, want) {
		t.Errorf("flags %v, want %v", flags, want)
	}
	// Spaces round the marker.
	flags, _, _ = parseFlagsForTest(t, "CM, U ,UNEC")
	if want := []string{"CM", "U", "NEC"}; !slices.Equal(flags, want) {
		t.Errorf("flags %v, want %v", flags, want)
	}
	// An older name behind the marker is read as the older name is.
	flags, _, config := parseFlagsForTest(t, "CM,UTEL:2323")
	if want := []string{"CM", "U"}; !slices.Equal(flags, want) {
		t.Errorf("flags %v, want %v", flags, want)
	}
	if got := config.Protocols["ITN"]; len(got) != 1 || got[0].Port != 2323 {
		t.Errorf("UTEL:2323: ITN %+v", got)
	}
	// CM and MO behind the marker count.
	p := New(false)
	for field, want := range map[string][2]bool{"XA,UCM:": {true, false}, "XA,UMO": {false, true}, "XA,UNEC": {false, false}} {
		got, _ := p.parseFlagsWithConfig(field)
		if cm, mo := p.hasFlagNamed(got, "CM"), p.hasFlagNamed(got, "MO"); cm != want[0] || mo != want[1] {
			t.Errorf("%s: CM %v, MO %v; want %v, %v", field, cm, mo, want[0], want[1])
		}
	}
}
