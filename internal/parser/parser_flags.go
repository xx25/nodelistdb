package parser

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	"github.com/nodelistdb/internal/database"
	flagtable "github.com/nodelistdb/internal/flags"
)

// defaultPorts contains the standard port numbers for FidoNet internet protocols
var defaultPorts = database.DefaultProtocolPorts

// parseFlagsWithConfig extracts flags and builds structured internet configuration.
// It returns a slice of flag strings and a JSON-encoded InternetConfiguration.
func (p *Parser) parseFlagsWithConfig(flagsStr string) ([]string, []byte) {
	// Pre-allocate flags slice with typical capacity
	flags := make([]string, 0, 10)

	// Create new maps for each node to avoid cross-contamination
	protocols := make(map[string][]database.InternetProtocolDetail, 10)
	defaults := make(database.DefaultAddresses, 5)
	emailProtocols := make(map[string][]database.EmailProtocolDetail, 3)
	infoFlags := make([]string, 0, 3)

	if flagsStr == "" {
		return flags, nil
	}

	// Parse comma-separated flags
	for _, part := range p.flagTokens(flagsStr) {
		// Handle flags with parameters (e.g., INA:hostname, U:time)
		if colonIndex := strings.Index(part, ":"); colonIndex > 0 {
			p.parseFlagWithValue(part, colonIndex, &flags, protocols, defaults, emailProtocols)
		} else {
			p.parseFlagWithoutValue(part, &flags, protocols, emailProtocols, &infoFlags)
		}
	}

	applyINAPort(defaults, protocols)

	// Build JSON config
	internetConfig := p.buildInternetConfig(protocols, defaults, emailProtocols, infoFlags)

	return flags, internetConfig
}

// flagTokens splits the flags field at its commas, and undoes one habit of
// older lists: the U that marks the start of the user flags written onto the
// first of them with no comma between ("UNEC", "UVFC", "UIBN:host"). FTS-5001
// section 6.1 deprecates that form and tells a reader to strip the U before
// looking at the flag.
//
// It is taken off only when what is left is a flag this parser knows.
// Anything else that begins with U ("UUCP", "UFAX") stays whole: a flag in
// its own right, or one not known here either way. The marker is given back
// as a U of its own, unless the line has had one already.
func (p *Parser) flagTokens(flagsStr string) []string {
	parts := strings.Split(flagsStr, ",")
	tokens := make([]string, 0, len(parts)+1)
	// A line may have both: "UNEC,U,VFC". Its own U, wherever it stands,
	// is the only one it gets.
	marked := false
	for _, part := range parts {
		if strings.EqualFold(strings.TrimSpace(part), "U") {
			marked = true
			break
		}
	}
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if flag, joined := p.joinedUserFlag(part); joined {
			if !marked {
				tokens = append(tokens, "U")
				marked = true
			}
			part = flag
		}
		tokens = append(tokens, part)
	}
	return tokens
}

// joinedUserFlag reports whether a token is the user-flag marker written
// onto a known flag, and returns that flag as written, value and all.
func (p *Parser) joinedUserFlag(token string) (string, bool) {
	if token == "" || token[0] != 'U' {
		return "", false
	}
	flag := token[1:]
	name, _, _ := strings.Cut(flag, ":")
	if len(name) < 2 {
		// nothing after the U, a value alone, or one of the table's two
		// one-letter entries
		return "", false
	}
	if name == flag && name != strings.ToUpper(name) {
		// "UTel" and "UTCp": with a small letter and no value, what follows
		// the U is hours of the day and not TEL or TCP, and a marker joined
		// to an online-time flag is left alone.
		if _, online := flagtable.GetTFlagInfo(name); online {
			return "", false
		}
	}
	name = strings.ToUpper(name)
	if _, known := p.ModernFlagMap[name]; !known && olderNames[name] == "" {
		return "", false
	}
	return flag, true
}

// olderNames are the names FTS-5001's first revision told nodelist keepers
// to replace, and what each became. Nodelists went on writing them.
var olderNames = map[string]string{
	"BND": "IBN",
	"TEL": "ITN",
	"TCP": "IP",
}

// parseFlagWithValue handles flags that have a value after a colon (e.g., INA:hostname).
func (p *Parser) parseFlagWithValue(
	part string,
	colonIndex int,
	flags *[]string,
	protocols map[string][]database.InternetProtocolDetail,
	defaults database.DefaultAddresses,
	emailProtocols map[string][]database.EmailProtocolDetail,
) {
	// Flag names are matched in any letter case: nodelists write "ibn:24555"
	// and "ina:host" too. A flag that is not recognised is kept as written.
	flagName := strings.ToUpper(strings.TrimSpace(part[:colonIndex]))
	flagValue := strings.TrimSpace(part[colonIndex+1:])

	switch flagName {
	// Connection protocols
	case "IBN", "IFC", "ITN", "IVM", "IFT":
		p.addProtocolDetail(flagName, flagValue, protocols)

	// Default internet address
	case "INA":
		addDefault(defaults, "INA", flagValue)

	// Email protocols.
	//
	// IEM carries the node's default email address (FTS-5001 rev 4: "sets the
	// default email address for other flags (similar to INA)"), so an addressed
	// IEM belongs in defaults where the resolver looks for it. A valueless
	// "IEM:" still advertises the capability, so it is kept as a bare entry
	// rather than dropped by addDefault.
	case "IEM":
		if flagValue == "" {
			p.addEmailProtocol(flagName, "", emailProtocols)
			return
		}
		addDefault(defaults, "IEM", flagValue)

	// IUC/EMA/EVY are listed here alongside the FTS-5001 flags because
	// parseFlagWithoutValue already routes their bare forms into
	// emailProtocols. Without them the addressed forms fell through to
	// default: and were stored verbatim in flags[] ("EMA:user@host"), which
	// hid them from every internet_config reader. EMA and EVY are not FTSC
	// flags -- they appear nowhere in the FTSC archive -- but they occur in
	// real nodelists and are recorded as observed conventions.
	case "IMI", "ITX", "ISE", "IUC", "EMA", "EVY":
		p.addEmailProtocol(flagName, flagValue, emailProtocols)

	// General IP flag
	case "IP":
		p.addProtocolDetail(flagName, flagValue, protocols)

	// The names IBN, ITN and IP replaced (FTS-5001.001: "BND -> IBN", "TEL ->
	// ITN", "TCP -> IP"), with an address or a port. The bare forms are read
	// the same way in parseFlagWithoutValue.
	case "BND", "TEL", "TCP":
		p.addProtocolDetail(olderNames[flagName], flagValue, protocols)

	// User flags with values (U:time, T:zone)
	case "U", "T", "Tyz":
		*flags = append(*flags, part)

	default:
		// Unknown flag with parameter - store as-is
		*flags = append(*flags, part)
	}
}

// parseFlagWithoutValue handles flags without values (e.g., IBN, CM, MO).
func (p *Parser) parseFlagWithoutValue(
	part string,
	flags *[]string,
	protocols map[string][]database.InternetProtocolDetail,
	emailProtocols map[string][]database.EmailProtocolDetail,
	infoFlags *[]string,
) {
	// Flag names are matched in any letter case, and recorded under their
	// upper-case name; a flag that is not recognised is kept as written.
	// The one exception is a well-formed online-time flag: there the case of
	// each letter is the half hour, so "Tel" is 04:30 to 11:30 and not TEL.
	name := strings.ToUpper(part)
	if name != part {
		if _, online := flagtable.GetTFlagInfo(part); online {
			name = part
		}
	}

	switch name {
	// Connection protocol flags without values
	case "IBN", "IFC", "ITN", "IVM", "IFT", "INA", "IP":
		detail := database.InternetProtocolDetail{}
		if defaultPort, ok := defaultPorts[name]; ok {
			detail.Port = defaultPort
		}
		if protocols[name] == nil {
			protocols[name] = []database.InternetProtocolDetail{}
		}
		protocols[name] = append(protocols[name], detail)

	// Email protocol flags without values.
	//
	// A bare IEM advertises "an unspecified mail tunnelling method" with no
	// address (FTS-5001 rev 4). It has no value to put in defaults, so it is
	// recorded as a capability here; previously it fell through to default:
	// and landed in flags[], invisible to internet_config readers.
	case "IEM", "IMI", "ITX", "ISE", "IUC", "EMA", "EVY":
		if emailProtocols[name] == nil {
			emailProtocols[name] = []database.EmailProtocolDetail{}
		}
		emailProtocols[name] = append(emailProtocols[name], database.EmailProtocolDetail{})

	// Information flags (FTS-1038)
	case "INO4", "ICM":
		*infoFlags = append(*infoFlags, name)

	// The names FTS-5001's first revision replaced, read as what they
	// became: BND is IBN, TEL is ITN, TCP is IP. TCP has the form of an
	// online-time flag too (02:00 to 15:00); every list that writes it means
	// the Internet, most of them beside IBN or on a node that is CM.
	case "BND", "TEL", "TCP":
		target := olderNames[name]
		protocols[target] = append(protocols[target], database.InternetProtocolDetail{Port: defaultPorts[target]})

	default:
		// Regular flag
		*flags = append(*flags, part)
	}
}

// addDefault records a default-address value (INA, IEM), keeping every value a
// line carries. A flag may legitimately repeat ("INA:a,INA:b"), so values are
// appended rather than overwritten; exact repeats are dropped.
func addDefault(defaults database.DefaultAddresses, flagName, flagValue string) {
	if flagValue == "" {
		return
	}
	for _, existing := range defaults[flagName] {
		if existing == flagValue {
			return
		}
	}
	defaults[flagName] = append(defaults[flagName], flagValue)
}

// applyINAPort moves a port written into INA (INA:host:24555) onto the
// protocol it belongs to, leaving only the host in defaults. The port replaces
// a default port on entries without their own address, so a bare IBN becomes
// IBN on 24555 while IBN:24556 or IBN:other.host keep what they say. An
// explicit IBN:24554 cannot be told from a bare IBN here and also takes the
// INA port. The first INA carrying a port wins.
func applyINAPort(defaults database.DefaultAddresses, protocols map[string][]database.InternetProtocolDetail) {
	inaPort := 0
	values := defaults["INA"]
	if len(values) == 0 {
		return
	}
	hosts := make([]string, 0, len(values))
	for _, value := range values {
		host, port := database.SplitINA(value)
		if inaPort == 0 {
			inaPort = port
		}
		if !slices.Contains(hosts, host) {
			hosts = append(hosts, host)
		}
	}
	defaults["INA"] = hosts
	if inaPort == 0 {
		return
	}

	// A bare IP or INA is a marker, not something to dial. Counted among the
	// protocols, it left a node with one real protocol looking as if it had
	// two, and the port was then applied to neither.
	names := make([]string, 0, len(protocols))
	for name := range protocols {
		if name == "IP" || name == "INA" {
			continue
		}
		names = append(names, name)
	}
	target := database.INAPortProtocol(names)
	if len(names) == 0 && len(protocols["IP"]) > 0 {
		// Nothing to dial but the bare IP: the port stays with it, as it
		// always did, and is not dropped.
		target = "IP"
	}
	if target == "" {
		return
	}
	for i, detail := range protocols[target] {
		if detail.Address == "" && (detail.Port == 0 || detail.Port == defaultPorts[target]) {
			protocols[target][i].Port = inaPort
		}
	}
}

// addProtocolDetail adds a protocol detail to the protocols map.
func (p *Parser) addProtocolDetail(
	flagName string,
	flagValue string,
	protocols map[string][]database.InternetProtocolDetail,
) {
	detail := database.InternetProtocolDetail{}
	if flagValue == "" {
		// "IBN:" with nothing after the colon says what a bare IBN says. It
		// used to be dropped altogether: not a protocol, not a flag.
		if defaultPort, ok := defaultPorts[flagName]; ok {
			detail.Port = defaultPort
		}
		protocols[flagName] = append(protocols[flagName], detail)
		return
	}
	if flagValue != "" {
		addr, port := p.parseProtocolValue(flagValue)
		if addr != "" {
			detail.Address = addr
		}
		if port > 0 {
			detail.Port = port
		} else if defaultPort, ok := defaultPorts[flagName]; ok && addr != "" {
			detail.Port = defaultPort
		}
	}
	if detail.Address != "" || detail.Port > 0 {
		if protocols[flagName] == nil {
			protocols[flagName] = []database.InternetProtocolDetail{}
		}
		protocols[flagName] = append(protocols[flagName], detail)
	}
}

// addEmailProtocol adds an email protocol detail to the emailProtocols map.
func (p *Parser) addEmailProtocol(
	flagName string,
	flagValue string,
	emailProtocols map[string][]database.EmailProtocolDetail,
) {
	emailDetail := database.EmailProtocolDetail{}
	if flagValue != "" {
		emailDetail.Email = flagValue
	}
	if emailProtocols[flagName] == nil {
		emailProtocols[flagName] = []database.EmailProtocolDetail{}
	}
	emailProtocols[flagName] = append(emailProtocols[flagName], emailDetail)
}

// parseProtocolValue determines if a value is an address, port, or both.
// It returns the address (if present) and port number (if present).
func (p *Parser) parseProtocolValue(value string) (address string, port int) {
	// Check if it's a port number only
	if portNum, err := strconv.Atoi(value); err == nil && portNum > 0 && portNum < 65536 {
		return "", portNum
	}

	// Check for IPv6 address in brackets
	if strings.HasPrefix(value, "[") && strings.Contains(value, "]") {
		// IPv6 with optional port: [::1]:port
		bracketEnd := strings.Index(value, "]")
		address = value[:bracketEnd+1]
		if bracketEnd+1 < len(value) && value[bracketEnd+1] == ':' {
			if p, err := strconv.Atoi(value[bracketEnd+2:]); err == nil && p > 0 && p < 65536 {
				port = p
			}
		}
		return address, port
	}

	// Check for standard address:port format
	if lastColon := strings.LastIndex(value, ":"); lastColon > 0 {
		// Make sure it's not part of IPv6 without brackets (IPv6 has multiple colons)
		if strings.Count(value[:lastColon], ":") <= 1 {
			// Standard host:port or IPv4:port
			possiblePort := value[lastColon+1:]
			if p, err := strconv.Atoi(possiblePort); err == nil && p > 0 && p < 65536 {
				return value[:lastColon], p
			}
		}
	}

	// It's just an address (hostname, IPv4, or unbracketed IPv6)
	return value, 0
}

// buildInternetConfig builds the JSON configuration from parsed flag data.
func (p *Parser) buildInternetConfig(
	protocols map[string][]database.InternetProtocolDetail,
	defaults database.DefaultAddresses,
	emailProtocols map[string][]database.EmailProtocolDetail,
	infoFlags []string,
) []byte {
	// Build JSON config if we have any internet-related data
	if len(protocols) > 0 || len(defaults) > 0 || len(emailProtocols) > 0 || len(infoFlags) > 0 {
		config := database.InternetConfiguration{
			Protocols:      protocols,
			Defaults:       defaults,
			EmailProtocols: emailProtocols,
			InfoFlags:      infoFlags,
		}

		configJSON, err := json.Marshal(config)
		if err == nil {
			return configJSON
		}
	}

	return nil
}

// parseAdvancedFlags parses flags with full categorization for backward compatibility.
// This function is primarily kept for extracting modem flags.
func (p *Parser) parseAdvancedFlags(flagsStr string) ([]string, []string, []string, []int, []string, []string) {
	var allFlags []string
	var internetProtocols []string
	var internetHostnames []string
	var internetPorts []int
	var internetEmails []string
	var modemFlags []string

	if flagsStr == "" {
		return allFlags, internetProtocols, internetHostnames, internetPorts, internetEmails, modemFlags
	}

	// Parse comma-separated flags
	for _, part := range p.flagTokens(flagsStr) {
		// Categorize flag. The table is spelled in upper case; nodelists,
		// like the specification itself, also write "V32b" and "V42b".
		// flags[] keeps the token as the line wrote it. modem_flags is
		// the classification, read by searches, statistics and history,
		// and gets the flag under its one name: "V32B" however written.
		flagKey := strings.ToUpper(strings.Split(part, ":")[0])
		if info, exists := p.ModernFlagMap[flagKey]; exists {
			switch info.Category {
			case "modem":
				modemFlags = append(modemFlags, strings.ToUpper(part))
			case "internet":
				// Handle internet flags with values
				if colonIndex := strings.Index(part, ":"); colonIndex > 0 && info.HasValue {
					flagName := part[:colonIndex]
					value := part[colonIndex+1:]
					internetProtocols = append(internetProtocols, flagName)

					// Parse address/port
					if strings.Contains(value, ".") || strings.Contains(value, ":") {
						internetHostnames = append(internetHostnames, value)
					} else if port, err := strconv.Atoi(value); err == nil {
						internetPorts = append(internetPorts, port)
					}

					// Handle email addresses
					if flagName == "IEM" || flagName == "IMI" || flagName == "ITX" {
						internetEmails = append(internetEmails, value)
					}
				} else {
					internetProtocols = append(internetProtocols, part)
				}
			}
		}

		// Always add to all flags
		allFlags = append(allFlags, part)
	}

	return allFlags, internetProtocols, internetHostnames, internetPorts, internetEmails, modemFlags
}

// hasFlagNamed reports whether the flags hold the named flag, alone or with
// something after a colon. Lists of 1987 to 1992 write Continuous Mail and
// Mail Only as "CM:" and "MO:", and some give hours ("MO:10pm-6am"); the
// token stays in the flags as written, and it still says CM or MO.
//
// The same lists also write Continuous Mail among the mail period flags, as
// "#CM:" or "!CM:": their own legend gives "#CM: Accepts mail 24 hours per
// day", the mark saying whether the modem is Bell 212 compatible. That is
// CM too. The legend has no such form for MO, and none is read.
func (p *Parser) hasFlagNamed(flags []string, name string) bool {
	for _, f := range flags {
		head, _, _ := strings.Cut(f, ":")
		if name == "CM" && (strings.HasPrefix(head, "#") || strings.HasPrefix(head, "!")) {
			head = head[1:]
		}
		if strings.EqualFold(head, name) {
			return true
		}
	}
	return false
}

// hasFlag checks if a specific flag exists in the flags slice (case-insensitive).
func (p *Parser) hasFlag(flags []string, flag string) bool {
	for _, f := range flags {
		if strings.EqualFold(f, flag) {
			return true
		}
	}
	return false
}
