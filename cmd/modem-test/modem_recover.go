package main

import (
	"context"
	"time"

	"github.com/xx25/go-modem"
)

// modemRecoverInterval is the pause between attempts to bring a modem back.
var modemRecoverInterval = 30 * time.Second

// recoverableModem is the part of a modem needed to bring it back into service.
type recoverableModem interface {
	Reset() error
	Close() error
	Open() error
	IsUSBDevice() bool
	USBReset() error
}

var _ recoverableModem = (*modem.Modem)(nil)

// mayHaveRung reports whether a dial that returned an error had reached the
// point of sending the dial command. Such a number may have rung, or may be
// ringing still, so it must not be dialled again: that is a result, however
// poor. Only errors known to come before the command are not.
func mayHaveRung(result *modem.DialResult) bool {
	if result == nil {
		return false
	}
	switch result.Error {
	case "modem not open", "modem in data mode", "DSR low", "empty phone number":
		return false
	}
	return true
}

// recoverModem brings a modem back after a local fault (port closed, no reply
// to AT commands). Such a fault before the dial command went out is not a
// result for the node being called, so the caller dials again once this
// returns true; after it, see mayHaveRung. It tries a
// reset, then closing and reopening the port (with a USB reset for USB
// modems), and keeps trying until the modem
// answers or ctx is cancelled (false).
func recoverModem(ctx context.Context, m recoverableModem, info func(format string, args ...interface{})) bool {
	for attempt := 1; ; attempt++ {
		if err := m.Reset(); err == nil {
			info("Modem recovered by reset (attempt %d)", attempt)
			return true
		}
		_ = m.Close()
		err := m.Open()
		if err != nil && m.IsUSBDevice() {
			if usbErr := m.USBReset(); usbErr == nil {
				info("USB reset done, reopening the port")
				_ = m.Close()
				err = m.Open()
			}
		}
		if err == nil {
			info("Modem recovered by reopening the port (attempt %d)", attempt)
			return true
		}
		info("Modem still unusable (attempt %d): %v; next try in %s", attempt, err, modemRecoverInterval)
		select {
		case <-ctx.Done():
			return false
		case <-time.After(modemRecoverInterval):
		}
	}
}
