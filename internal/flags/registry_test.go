package flags_test

import (
	"sort"
	"strings"
	"testing"

	"github.com/nodelistdb/internal/database"
	"github.com/nodelistdb/internal/flags"
	nodelist "github.com/xx25/go-nodelist"
)

// Flag knowledge lives in the shared registry. These tests tie what this
// repository still decides for itself to it, so a change on either side
// shows up here instead of in the stored data.

// The parser files a flag under modem_flags or the Internet arrays by
// its category in GetParserFlagMap, and for an Internet flag reads a
// value only if the map says it has one. Of every other name it matters
// that it is there at all: the parser splits a user-flag marker from a
// joined flag ("UNEC") when the flag is a name in the map. These three lists
// are therefore what gets stored, written out: a change to any of them, also
// one that comes with a new version of the registry, changes new imports and
// needs the rows already there looked at.
const (
	classifiedModem = "CSP H14 H16 H96 HST ISDN MAX MNP PEP V110H V110L V120H V120L V21 V22 V23 V29 V32 V32B V32T V33 V34 V42 V42B V90C V90S VFC X2C X2S X75 Z19 ZYX"
	// "+" marks an Internet flag that is read with a value.
	classifiedInternet = "EMA+ EVY+ IBN+ ICM IEM+ IFC+ IFT+ IMI+ INA+ INO4 IP+ ISE+ ITN+ ITX+ IUC+ IVM+"
	// T left the table on its own: one letter is never split from a U.
	knownOtherwise = "#01 #02 #08 #09 #18 #20 CDP CM DA ENC LO MN MO NC NEC NPK PING RE REC RPK SA SDS SMH SU TRACE U WE WK XA XB XC XP XR XW XX ZEC"
)

func TestWhatTheParserFilesIsUnchanged(t *testing.T) {
	var modem, internet, other []string
	for name, info := range flags.GetParserFlagMap() {
		switch info.Category {
		case "modem":
			modem = append(modem, name)
		case "internet":
			if info.HasValue {
				name += "+"
			}
			internet = append(internet, name)
		default:
			other = append(other, name)
		}
	}
	sort.Strings(modem)
	sort.Strings(internet)
	sort.Strings(other)
	if got := strings.Join(other, " "); got != knownOtherwise {
		t.Errorf("other names the parser knows:\n got %s\nwant %s", got, knownOtherwise)
	}
	if got := strings.Join(modem, " "); got != classifiedModem {
		t.Errorf("modem flags the parser classifies:\n got %s\nwant %s", got, classifiedModem)
	}
	if got := strings.Join(internet, " "); got != classifiedInternet {
		t.Errorf("Internet flags the parser classifies:\n got %s\nwant %s", got, classifiedInternet)
	}
}

// Every flag is described, and the parser map is the descriptions minus
// the names held back.
func TestParserMapIsTheRegistryMinusTheDescribedOnly(t *testing.T) {
	parser := flags.GetParserFlagMap()
	described := flags.GetFlagDescriptions()
	if len(described) != len(nodelist.KnownFlags()) {
		t.Errorf("%d flags described, %d in the registry", len(described), len(nodelist.KnownFlags()))
	}
	var missing []string
	for name, info := range described {
		p, ok := parser[name]
		if !ok {
			missing = append(missing, name)
			continue
		}
		if p.Category != info.Category || p.HasValue != info.HasValue {
			t.Errorf("%s: parser map says %+v, descriptions say %+v", name, p, info)
		}
	}
	sort.Strings(missing)
	if got := strings.Join(missing, " "); got != "#17 BND GUUCP TCP TEL TELNET VMD" {
		t.Errorf("described and not classified: %s", got)
	}
}

// The default ports this repository applies when a protocol flag names
// none, against the registry's. Only the older names have none here: BND
// and TEL get theirs as IBN and ITN, and TELNET and VMD are not read.
func TestDefaultPortsAgreeWithTheRegistry(t *testing.T) {
	var absent []string
	for _, f := range nodelist.KnownFlags() {
		if f.Internet != nodelist.InternetProtocol || f.DefaultPort == 0 {
			continue
		}
		port, ok := database.DefaultProtocolPorts[f.Name]
		if !ok {
			absent = append(absent, f.Name)
			continue
		}
		if port != f.DefaultPort {
			t.Errorf("%s: default port %d here, %d in the registry", f.Name, port, f.DefaultPort)
		}
	}
	sort.Strings(absent)
	if got := strings.Join(absent, " "); got != "BND TEL TELNET VMD" {
		t.Errorf("protocol flags with a default port in the registry and none here: %s", got)
	}
	for name := range database.DefaultProtocolPorts {
		if f, ok := nodelist.LookupFlag(name); !ok || f.Internet != nodelist.InternetProtocol || f.DefaultPort == 0 {
			t.Errorf("%s has a default port here and none in the registry", name)
		}
	}
}
