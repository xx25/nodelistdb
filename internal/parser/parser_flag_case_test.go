package parser

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/nodelistdb/internal/database"
)

func parseFlagsForTest(t *testing.T, field string) (flags, modem []string, config database.InternetConfiguration) {
	t.Helper()
	p := New(false)
	flags, raw := p.parseFlagsWithConfig(field)
	_, _, _, _, _, modem = p.parseAdvancedFlags(field)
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
		for name, port := range map[string]int{"IBN": 24554, "ITN": 23, "IVM": 0, "IP": 0} {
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
