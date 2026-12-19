package api

import "testing"

// The record that showed the fault: 2:5010/278 answered with a login prompt
// that returned our EMSI_DAT, and the result was stored as that node's session.
func echoedResult() ModemTestResultRequest {
	return ModemTestResultRequest{
		Zone: 2, Net: 5010, Node: 278,
		Success:        true,
		SystemName:     "Aeroport BBS",
		MailerInfo:     "NodelistDB dev-unknown",
		Addresses:      []string{"2:5020/2021.2021"},
		OurAddress:     "2:5020/2021.2021",
		ResponseType:   "emsi",
		RemoteLocation: "Moscow",
		RemoteSysop:    "Somebody",
		ConnectSpeed:   28800,
		ModemProtocol:  "V.34",
		ConnectString:  "CONNECT 28800",
		OperatorName:   "Plusofon",
		EMSITimeMs:     2000,
	}
}

func TestEchoedHandshakeIsStoredAsFailure(t *testing.T) {
	got := withoutEcho(echoedResult())
	if got.Success || got.Error != echoError {
		t.Fatalf("echo kept as a session: success=%v error=%q", got.Success, got.Error)
	}
	if got.SystemName != "" || got.MailerInfo != "" || got.Addresses != nil || got.ResponseType != "" ||
		got.RemoteLocation != "" || got.RemoteSysop != "" || got.AddressValid {
		t.Fatalf("our own identity was kept: %+v", got)
	}
	if got.ConnectSpeed != 28800 || got.ModemProtocol != "V.34" || got.EMSITimeMs != 2000 ||
		got.ConnectString != "CONNECT 28800" || got.OperatorName != "Plusofon" {
		t.Fatalf("the call itself was lost: %+v", got)
	}
	input := baseModemResultInput("caller", "cli", got)
	if input.Success || input.Error != echoError || input.ConnectSpeed != 28800 {
		t.Fatalf("stored input: success=%v error=%q speed=%d", input.Success, input.Error, input.ConnectSpeed)
	}
}

func TestEchoIsKnownByTheAddressWeAnnounced(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*ModemTestResultRequest)
		echo   bool
	}{
		"our one address":                  {func(r *ModemTestResultRequest) {}, true},
		"our address in another case":      {func(r *ModemTestResultRequest) { r.OurAddress = " 2:5020/2021.2021 "; r.MailerInfo = "" }, true},
		"a node with our mailer name":      {func(r *ModemTestResultRequest) { r.Addresses = []string{"2:5010/278"} }, false},
		"our address among the node's own": {func(r *ModemTestResultRequest) { r.Addresses = []string{"2:5010/278", "2:5020/2021.2021"} }, false},
		"no address at all":                {func(r *ModemTestResultRequest) { r.Addresses = nil }, false},
		"a failed handshake":               {func(r *ModemTestResultRequest) { r.Success = false }, false},
		"addresses joined into one string": {func(r *ModemTestResultRequest) { r.Addresses = []string{"2:5020/2021.2021 2:5010/278"} }, false},
		"no word of what we announced":     {func(r *ModemTestResultRequest) { r.OurAddress = "" }, false},
	} {
		r := echoedResult()
		tc.change(&r)
		if got := isEchoedHandshake(r); got != tc.echo {
			t.Errorf("%s: echo=%v, want %v", name, got, tc.echo)
		}
		if !tc.echo {
			kept := withoutEcho(r)
			if kept.Success != r.Success || kept.MailerInfo != r.MailerInfo || kept.SystemName != r.SystemName ||
				len(kept.Addresses) != len(r.Addresses) || kept.Error != r.Error {
				t.Errorf("%s: a result that is no echo was changed: %+v", name, kept)
			}
		}
	}
}
