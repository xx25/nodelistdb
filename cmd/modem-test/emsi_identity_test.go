package main

import (
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/xx25/go-emsi"
)

const testAddress = "2:5020/2021.2021"

// callerHandshake runs our calling side against far and returns its verdict.
func callerHandshake(t *testing.T, protocols []string, far func(net.Conn)) error {
	t.Helper()
	near, remote := net.Pipe()
	defer near.Close()
	defer remote.Close()
	go far(remote)
	cfg := emsi.DefaultConfig()
	cfg.Protocols = offeredProtocols(protocols)
	s := emsi.NewSessionWithInfoAndConfig(near, testAddress, "System", "Sysop", "Place", cfg)
	s.SetTimeout(5 * time.Second)
	err := s.HandshakeCaller()
	return checkNotEcho(err, s.GetRemoteInfo(), testAddress)
}

// A login prompt that echoes what it is sent returns our own EMSI_DAT, valid
// checksum and all. That is a modem answering, not a mailer.
func TestEchoedHandshakeIsNotASession(t *testing.T) {
	err := callerHandshake(t, nil, func(c net.Conn) {
		_, _ = c.Write([]byte("**EMSI_REQA77E\rraspberrypi login: "))
		buf := make([]byte, 4096)
		for {
			n, err := c.Read(buf)
			if err != nil {
				return
			}
			go func(b []byte) { _, _ = c.Write(b) }(append([]byte(nil), buf[:n]...))
		}
	})
	if !errors.Is(err, errEMSIEcho) {
		t.Errorf("verdict %v, want %v", err, errEMSIEcho)
	}
}

// With no protocols configured our EMSI_DAT must say so: a mailer that reads
// ZMO or ZAP there starts sending files.
func TestNoProtocolsAreOfferedAsNCP(t *testing.T) {
	for _, tt := range []struct {
		configured []string
		want       string
	}{{nil, "{NCP"}, {[]string{}, "{NCP"}, {[]string{"HYD", "ZMO"}, "{HYD,ZMO"}} {
		sent := make(chan string, 1)
		_ = callerHandshake(t, tt.configured, func(c net.Conn) {
			_, _ = c.Write([]byte("**EMSI_REQA77E\r"))
			var got strings.Builder
			buf := make([]byte, 4096)
			for !strings.Contains(got.String(), "{IDENT}") {
				n, err := c.Read(buf)
				if err != nil {
					break
				}
				got.Write(buf[:n])
			}
			sent <- got.String()
			c.Close()
		})
		if dat := <-sent; !strings.Contains(dat, tt.want) || (len(tt.configured) == 0 && (strings.Contains(dat, "ZMO") || strings.Contains(dat, "ZAP"))) {
			t.Errorf("%v: our EMSI_DAT is %q", tt.configured, dat)
		}
	}
}

func TestCheckNotEchoKeepsRealResults(t *testing.T) {
	failure := errors.New("carrier lost")
	if err := checkNotEcho(failure, nil, testAddress); err != failure {
		t.Errorf("a failure became %v", err)
	}
	for _, addrs := range [][]string{nil, {"2:5005/82@fidonet"}, {testAddress, "2:5020/1"}} {
		if err := checkNotEcho(nil, &emsi.EMSIData{Addresses: addrs}, testAddress); err != nil {
			t.Errorf("%v: %v", addrs, err)
		}
	}
}
