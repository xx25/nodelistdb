package flags

import nodelist "github.com/xx25/go-nodelist"

// FlagInfo contains metadata about flag types
type FlagInfo struct {
	Category    string `json:"category"`    // modem, internet, capability, filerequest, gateway, schedule, user
	HasValue    bool   `json:"has_value"`   // whether flag takes a parameter
	Description string `json:"description"` // human-readable description
}

// describedOnly lists the names the shared registry knows and the parser
// is not told about. They are described, so a flag badge can explain them,
// and kept out of GetParserFlagMap, because that map decides what the parser
// stores: a name in it is filed by its category, and a user-flag marker
// joined to it ("UGUUCP") is split off.
//
//   - BND, TEL and TCP are read by the parser on its own account, as IBN,
//     ITN and IP.
//   - TELNET and VMD, the other two names FTS-5001's first revision
//     replaced, occur in no nodelist as flags; BBS names do say TELNET.
//   - GUUCP and #17 were never in the table this one replaces. Adding a
//     name here changes what new imports store and needs the rows already
//     stored looked at, so it is done for its own sake and not in passing.
var describedOnly = map[string]bool{
	"BND": true, "TEL": true, "TCP": true, "TELNET": true, "VMD": true,
	"GUUCP": true, "#17": true,
}

// GetFlagDescriptions returns the complete flag documentation map. The
// T-prefixed time availability flags are not in it; GetTFlagInfo
// describes those.
func GetFlagDescriptions() map[string]FlagInfo {
	known := nodelist.KnownFlags()
	descriptions := make(map[string]FlagInfo, len(known))
	for _, f := range known {
		descriptions[f.Name] = FlagInfo{
			Category:    string(f.Category),
			HasValue:    f.HasValue,
			Description: f.Description,
		}
	}
	return descriptions
}

// GetTFlagInfo generates FlagInfo for T-prefixed time availability flags
func GetTFlagInfo(flag string) (FlagInfo, bool) {
	f, ok := nodelist.OnlineFlag(flag)
	if !ok {
		return FlagInfo{}, false
	}
	return FlagInfo{Category: string(f.Category), HasValue: f.HasValue, Description: f.Description}, true
}

// GetParserFlagMap returns a simplified map for parser use (without descriptions)
func GetParserFlagMap() map[string]ParserFlagInfo {
	parserMap := make(map[string]ParserFlagInfo)
	for _, f := range nodelist.KnownFlags() {
		if describedOnly[f.Name] {
			continue
		}
		parserMap[f.Name] = ParserFlagInfo{
			Category: string(f.Category),
			HasValue: f.HasValue,
		}
	}
	return parserMap
}

// ParserFlagInfo is the simplified version used by the parser
type ParserFlagInfo struct {
	Category string
	HasValue bool
}
