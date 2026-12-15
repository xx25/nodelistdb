package database

import (
	"net"
	"strconv"
	"strings"
)

// DefaultProtocolPorts holds the standard port of each FidoNet internet
// connection protocol.
var DefaultProtocolPorts = map[string]int{
	"IBN": 24554, // BinkP
	"ITN": 23,    // Telnet
	"IFC": 60179, // EMSI over TCP
	"IFT": 21,    // FTP
	"IVM": 3141,  // Vmodem
}

// SplitINA splits an INA value into its host and port.
//
// FTS-5001 puts a non-standard port on the protocol flag (IBN:24555), but some
// nodelist lines write it into INA instead (INA:host.example.org:24555), the
// way mailers accept it. Left joined, the value is not a hostname and every
// DNS lookup of it fails. A bracketed IPv6 literal loses its brackets. A value
// without a usable port, including a bare IPv6 literal, comes back unchanged
// with port 0.
func SplitINA(value string) (host string, port int) {
	if h, p, err := net.SplitHostPort(value); err == nil && h != "" {
		if n, err := strconv.Atoi(p); err == nil && n > 0 && n < 65536 {
			return h, n
		}
	}
	if strings.HasPrefix(value, "[") && strings.HasSuffix(value, "]") {
		return value[1 : len(value)-1], 0
	}
	return value, 0
}

// INAPortProtocol names the protocol a port written into INA belongs to, given
// the connection protocols a node lists: IBN when present, since that is what
// mailers dial INA:host:port with, otherwise the node's only protocol. With
// several protocols and no IBN the port cannot be attributed, and "" is
// returned.
func INAPortProtocol(protocols []string) string {
	for _, p := range protocols {
		if p == "IBN" {
			return p
		}
	}
	if len(protocols) == 1 {
		return protocols[0]
	}
	return ""
}
