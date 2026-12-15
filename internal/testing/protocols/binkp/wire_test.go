package binkp

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// The tests in this file decode and encode frames by hand. The probe takes
// its framing from the go-binkp library, so a mailer double built on the same
// library would agree with it about anything, right or wrong.

// rawFrame is one frame as it is on the wire: for a command frame the type
// byte and the argument exactly as sent, trailing NUL included.
type rawFrame struct {
	command bool
	typ     byte
	arg     string
}

// cmd builds the bytes of a command frame: the two-byte header with the top
// bit set and the length of type byte plus argument, the type, the argument.
func cmd(typ byte, arg string) []byte {
	b := make([]byte, 2, 3+len(arg))
	binary.BigEndian.PutUint16(b, 0x8000|uint16(1+len(arg)))
	b = append(b, typ)
	return append(b, arg...)
}

// readRaw reads one frame without interpreting its argument.
func readRaw(r io.Reader) (rawFrame, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return rawFrame{}, err
	}
	h := binary.BigEndian.Uint16(hdr[:])
	body := make([]byte, h&0x7FFF)
	if _, err := io.ReadFull(r, body); err != nil {
		return rawFrame{}, err
	}
	f := rawFrame{command: h&0x8000 != 0}
	if f.command && len(body) > 0 {
		f.typ, f.arg = body[0], string(body[1:])
	} else {
		f.arg = string(body)
	}
	return f, nil
}

// splitRaw decodes a recorded byte stream into frames.
func splitRaw(t *testing.T, b []byte) []rawFrame {
	t.Helper()
	var out []rawFrame
	r := bytes.NewReader(b)
	for r.Len() > 0 {
		f, err := readRaw(r)
		if err != nil {
			t.Fatalf("the recorded stream does not end on a frame boundary: %v", err)
		}
		out = append(out, f)
	}
	return out
}

// Frame types, by number: the tests name them without the library.
const (
	rawNUL  = 0
	rawADR  = 1
	rawPWD  = 2
	rawFILE = 3
	rawOK   = 4
	rawEOB  = 5
	rawERR  = 7
	rawSKIP = 10
)

// Empty frames, command bit clear and set.
var (
	emptyData    = []byte{0x00, 0x00}
	emptyCommand = []byte{0x80, 0x00}
)

// recordingConn keeps everything the probe writes.
type recordingConn struct {
	net.Conn
	mu    sync.Mutex
	wrote bytes.Buffer
}

func (c *recordingConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	c.wrote.Write(p)
	c.mu.Unlock()
	return c.Conn.Write(p)
}

func (c *recordingConn) written() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return bytes.Clone(c.wrote.Bytes())
}

// rawMailer is an answering mailer that writes exactly the bytes a test
// gives it and reads frames raw.
type rawMailer struct {
	t    *testing.T
	conn *net.TCPConn
}

// startRawMailer runs script against the one caller that connects. The test
// does not end before the script has: the listener is closed and the script
// joined in a cleanup, so nothing reports to a test that is already over.
func startRawMailer(t *testing.T, script func(m *rawMailer)) (addr string, done chan struct{}) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done = make(chan struct{})
	go func() {
		defer close(done)
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
		script(&rawMailer{t: t, conn: conn.(*net.TCPConn)})
	}()
	t.Cleanup(func() {
		ln.Close()
		<-done
	})
	return ln.Addr().String(), done
}

func (m *rawMailer) write(b ...[]byte) bool {
	for _, p := range b {
		if _, err := m.conn.Write(p); err != nil {
			m.t.Errorf("raw mailer write: %v", err)
			return false
		}
	}
	return true
}

// until reads frames up to and including the first command frame of the
// given type, and returns it.
func (m *rawMailer) until(typ byte) (rawFrame, bool) {
	for {
		f, err := readRaw(m.conn)
		if err != nil {
			m.t.Errorf("raw mailer: waiting for frame type %d: %v", typ, err)
			return rawFrame{}, false
		}
		if f.command && f.typ == typ {
			return f, true
		}
	}
}

// hold keeps the connection open, reading, until the caller closes it.
func (m *rawMailer) hold() { _, _ = io.Copy(io.Discard, m.conn) }

// flood writes b over and over until the caller goes away.
func (m *rawMailer) flood(b []byte) {
	chunk := bytes.Repeat(b, 2048)
	for {
		if _, err := m.conn.Write(chunk); err != nil {
			return
		}
	}
}

// dialProbe connects a probe to addr. Its connection is closed when the test
// ends, which is also what releases a mailer script that is still reading.
func dialProbe(t *testing.T, addr string) (*Session, *recordingConn) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	rec := &recordingConn{Conn: conn}
	t.Cleanup(func() { rec.Close() })
	s := NewSessionWithInfo(rec, "2:5001/5001", "Probe System", "A Sysop", "Somewhere")
	s.SetTimeout(5 * time.Second)
	return s, rec
}

// What the probe says to open a session, byte for byte: five M_NUL lines, its
// address, and the no-password word. Nothing else, and in this order.
func TestHandshakeBytesOnTheWire(t *testing.T) {
	addr, done := startRawMailer(t, func(m *rawMailer) {
		m.write(cmd(rawNUL, "SYS Raw Mailer"), cmd(rawADR, "1:320/219@fidonet"))
		if _, ok := m.until(rawPWD); ok {
			m.write(cmd(rawOK, ""))
		}
	})
	s, rec := dialProbe(t, addr)
	before := time.Now()
	if err := s.Handshake(); err != nil {
		t.Fatalf("handshake: %v", err)
	}
	after := time.Now()
	rec.Close()
	<-done

	wrote := rec.written()
	// The first frame and the last two in full, as bytes: the header is
	// 0x8000 | (1 + the argument's length), then the type, then the argument.
	first := append([]byte{0x80, 0x11, 0x00}, "SYS Probe System"...)
	if !bytes.HasPrefix(wrote, first) {
		t.Errorf("the stream starts %q, want %q", wrote[:min(len(wrote), len(first))], first)
	}
	last := append(append([]byte{0x80, 0x0C, 0x01}, "2:5001/5001"...), 0x80, 0x02, 0x02, '-')
	if !bytes.HasSuffix(wrote, last) {
		t.Errorf("the stream ends %q, want M_ADR then M_PWD as %q", wrote[max(0, len(wrote)-len(last)):], last)
	}

	got := splitRaw(t, wrote)
	want := []rawFrame{
		{true, rawNUL, "SYS Probe System"},
		{true, rawNUL, "ZYZ A Sysop"},
		{true, rawNUL, "LOC Somewhere"},
		{true, rawNUL, "VER NodelistDB/1.0 binkp/1.1"},
		{true, rawNUL, "TIME "}, // the value is the clock; checked below
		{true, rawADR, "2:5001/5001"},
		{true, rawPWD, "-"},
	}
	if len(got) != len(want) {
		t.Fatalf("the probe sent %d frames, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if i != 4 {
			if got[i] != want[i] {
				t.Errorf("frame %d is %+v, want %+v", i, got[i], want[i])
			}
			continue
		}
		// The time as the probe formats it, at one of the minutes the
		// handshake ran in. Compared as text: the zone may be a name or a
		// numeric offset, which no single layout parses back.
		stamp, ok := strings.CutPrefix(got[i].arg, "TIME ")
		if !got[i].command || got[i].typ != rawNUL || !ok {
			t.Errorf("frame 4 is %+v, want an M_NUL TIME line", got[i])
		} else if stamp != before.Format(time.RFC822) && stamp != after.Format(time.RFC822) {
			t.Errorf("TIME carries %q, want %q", stamp, before.Format(time.RFC822))
		}
	}
}

// A frame of size zero is obsolete and is to be dropped without ending the
// session (FTS-1026, section 4), whether its command bit is set or not. The
// probe's own decoder used to fail the handshake on one with the bit set.
func TestHandshakeSkipsZeroLengthFrames(t *testing.T) {
	addr, done := startRawMailer(t, func(m *rawMailer) {
		m.write(emptyCommand, cmd(rawNUL, "SYS Raw Mailer"), emptyData, cmd(rawADR, "1:320/219@fidonet"))
		if _, ok := m.until(rawPWD); ok {
			m.write(emptyCommand, cmd(rawOK, ""))
		}
	})
	s, rec := dialProbe(t, addr)
	err := s.Handshake()
	rec.Close()
	<-done
	if err != nil {
		t.Fatalf("handshake: %v", err)
	}
	info := s.GetNodeInfo()
	if info.SystemName != "Raw Mailer" {
		t.Errorf("SystemName = %q", info.SystemName)
	}
	if !reflect.DeepEqual(info.Addresses, []string{"1:320/219@fidonet"}) {
		t.Errorf("Addresses = %q", info.Addresses)
	}
}

// A mailer that sends nothing but empty frames gives the frame reader nothing
// to return, so the reader would go on until the timeout, one system call per
// two bytes. The budget for the handshake counts them, and the verdict is the
// one for running out of frames: decided by what was announced before.
func TestHandshakeIsBoundedAgainstEmptyFrames(t *testing.T) {
	for _, tc := range []struct {
		name     string
		announce [][]byte
		empty    []byte
		wantOK   bool
	}{
		{"nothing announced, data frames", nil, emptyData, false},
		{"nothing announced, command frames", nil, emptyCommand, false},
		{"address and system announced", [][]byte{cmd(rawNUL, "SYS Raw Mailer"), cmd(rawADR, "1:320/219@fidonet")}, emptyData, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			addr, _ := startRawMailer(t, func(m *rawMailer) {
				if !m.write(tc.announce...) {
					return
				}
				m.flood(tc.empty)
			})
			s, _ := dialProbe(t, addr)
			start := time.Now()
			err := s.Handshake()
			if took := time.Since(start); took > 2*time.Second {
				t.Errorf("the handshake took %v against a 5 s timeout; the flood was read to the end", took)
			}
			if (err == nil) != tc.wantOK {
				t.Errorf("handshake error = %v, want success = %v", err, tc.wantOK)
			}
		})
	}
}

// Fifty empty frames are within what the handshake tolerates; the mailer is
// still heard out.
func TestHandshakeToleratesEmptyFramesUpToItsBudget(t *testing.T) {
	addr, done := startRawMailer(t, func(m *rawMailer) {
		m.write(bytes.Repeat(emptyData, 50), cmd(rawNUL, "SYS Raw Mailer"), cmd(rawADR, "1:320/219@fidonet"))
		if _, ok := m.until(rawPWD); ok {
			m.write(cmd(rawOK, ""))
		}
	})
	s, rec := dialProbe(t, addr)
	err := s.Handshake()
	rec.Close()
	<-done
	if err != nil {
		t.Fatalf("handshake: %v", err)
	}
	if got := s.GetNodeInfo().SystemName; got != "Raw Mailer" {
		t.Errorf("SystemName = %q", got)
	}
}

// The same flood after the handshake must not hold the close-out either.
func TestCloseIsBoundedAgainstEmptyFrames(t *testing.T) {
	addr, _ := startRawMailer(t, func(m *rawMailer) {
		m.write(cmd(rawADR, "1:320/219@fidonet"))
		if _, ok := m.until(rawPWD); !ok {
			return
		}
		m.write(cmd(rawOK, ""))
		m.flood(emptyData)
	})
	s, _ := dialProbe(t, addr)
	if err := s.Handshake(); err != nil {
		t.Fatalf("handshake: %v", err)
	}
	start := time.Now()
	_ = s.Close()
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("the close-out took %v against a 5 s timeout; the flood was read to the end", took)
	}
}

// Argus, Radius and Taurus end every command argument with a NUL and count it
// in the frame length. The terminator is not part of the text: it must not
// reach the system name, the options, or the address list.
func TestNULTerminatedArgumentsAreText(t *testing.T) {
	addr, done := startRawMailer(t, func(m *rawMailer) {
		m.write(
			cmd(rawNUL, "SYS Raw Mailer\x00"),
			cmd(rawNUL, "OPT NR ND\x00"),
			cmd(rawADR, "1:320/219@fidonet 1:320/0@fidonet\x00"),
		)
		if _, ok := m.until(rawPWD); ok {
			m.write(cmd(rawOK, "non-secure\x00"))
		}
	})
	s, rec := dialProbe(t, addr)
	err := s.Handshake()
	rec.Close()
	<-done
	if err != nil {
		t.Fatalf("handshake: %v", err)
	}
	info := s.GetNodeInfo()
	if info.SystemName != "Raw Mailer" {
		t.Errorf("SystemName = %q", info.SystemName)
	}
	if !reflect.DeepEqual(info.Capabilities, []string{"NR", "ND"}) {
		t.Errorf("Capabilities = %q", info.Capabilities)
	}
	if !reflect.DeepEqual(info.Addresses, []string{"1:320/219@fidonet", "1:320/0@fidonet"}) {
		t.Errorf("Addresses = %q", info.Addresses)
	}
}

// The error a mailer gives is stored as the node's result; a terminator on it
// would be stored too.
func TestRemoteErrorTextHasNoTerminator(t *testing.T) {
	addr, done := startRawMailer(t, func(m *rawMailer) {
		m.write(cmd(rawADR, "1:320/219@fidonet\x00"), cmd(rawERR, "Too many sessions\x00"))
		m.hold()
	})
	s, rec := dialProbe(t, addr)
	err := s.Handshake()
	rec.Close()
	<-done
	if err == nil {
		t.Fatal("the handshake succeeded against a mailer that answered M_ERR")
	}
	if want := "failed to receive remote info: remote error: Too many sessions"; err.Error() != want {
		t.Errorf("error = %q, want %q", err.Error(), want)
	}
}

// Closing an empty session: our M_EOB, and for a file offered meanwhile an
// M_SKIP carrying the offer's own argument, byte for byte. A terminator the
// mailer put on its M_FILE is not echoed: the argument is text, and a mailer
// that NUL-terminates reads it either way.
func TestCloseBytesOnTheWire(t *testing.T) {
	const offer = "00000001.pkt 123 1700000000 0"
	addr, done := startRawMailer(t, func(m *rawMailer) {
		m.write(cmd(rawADR, "1:320/219@fidonet"))
		if _, ok := m.until(rawPWD); !ok {
			return
		}
		m.write(cmd(rawOK, ""), cmd(rawFILE, offer+"\x00"))
		if _, ok := m.until(rawSKIP); !ok {
			return
		}
		m.write(cmd(rawEOB, "")) // and hang up, which ends the caller's close-out at once
	})
	s, rec := dialProbe(t, addr)
	if err := s.Handshake(); err != nil {
		t.Fatalf("handshake: %v", err)
	}
	handshake := len(rec.written())
	_ = s.Close()
	<-done

	got := rec.written()[handshake:]
	want := append([]byte{0x80, 0x01, 0x05}, cmd(rawSKIP, offer)...) // M_EOB is a type byte and nothing else
	if !bytes.Equal(got, want) {
		t.Errorf("closing, the probe wrote %q, want %q", got, want)
	}
}

// afterAddress runs a mailer that announces its address, lets the caller
// finish speaking, and then ends its side with tail.
func afterAddress(t *testing.T, tail []byte) error {
	t.Helper()
	addr, done := startRawMailer(t, func(m *rawMailer) {
		m.write(cmd(rawADR, "1:320/219@fidonet"))
		if _, ok := m.until(rawPWD); !ok {
			return
		}
		m.write(tail)
		_ = m.conn.CloseWrite() // the caller reads to the end of what we sent
		m.hold()
	})
	s, rec := dialProbe(t, addr)
	err := s.Handshake()
	rec.Close()
	<-done
	return err
}

// A mailer that announces itself and then closes without an M_OK has still
// answered: the probe counts a clean end after M_ADR as one. A frame cut
// short is not a clean end, wherever the cut falls.
func TestEndOfStreamAfterAddress(t *testing.T) {
	if err := afterAddress(t, nil); err != nil {
		t.Errorf("a clean close after M_ADR failed the handshake: %v", err)
	}

	full := cmd(rawNUL, "SYS Raw Mailer")
	err := afterAddress(t, full[:len(full)-5])
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("a frame cut inside its argument gave %v, want an unexpected end of stream", err)
	}

	err = afterAddress(t, full[:2]) // the header, and none of what it promises
	if err == nil {
		t.Error("a header with no body counted as a clean close")
	}

	err = afterAddress(t, full[:1]) // half a header
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("half a header gave %v, want an unexpected end of stream", err)
	}
}
