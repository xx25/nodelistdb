package main

import (
	"errors"
	"strings"

	"github.com/nodelistdb/internal/version"
	"github.com/xx25/go-emsi"
)

// stampEMSIIdentity sets the mailer identity advertised in our outbound
// EMSI_DAT. NewSessionWithInfoAndConfig has neutral defaults, so without
// this the mailer name/version fields go out empty. Shared by the
// single-modem (main.go) and multi-modem (worker.go) paths.
func stampEMSIIdentity(cfg *emsi.Config) {
	cfg.MailerName = "NodelistDB"
	cfg.MailerVersion = version.GetVersionInfo()
}

// offeredProtocols is the protocol list for our EMSI_DAT. An empty one means a
// handshake with no file transfer, which has to be said: go-emsi reads an
// empty list as its default, ZMO and ZAP, and the answering mailer would start
// sending.
func offeredProtocols(configured []string) []string {
	if len(configured) == 0 {
		return []string{"NCP"}
	}
	return configured
}

// errEMSIEcho is a line that returned our own EMSI_DAT: a login prompt or a
// terminal behind the modem, not a mailer.
var errEMSIEcho = errors.New("the far end echoed our own EMSI_DAT, no mailer answered")

// checkNotEcho turns a handshake that "succeeded" with our own data into the
// failure it is. No other system announces exactly our address.
func checkNotEcho(err error, remote *emsi.EMSIData, ourAddress string) error {
	if err == nil && remote != nil && len(remote.Addresses) == 1 &&
		strings.EqualFold(remote.Addresses[0], ourAddress) {
		return errEMSIEcho
	}
	return err
}
