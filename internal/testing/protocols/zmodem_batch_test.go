package protocols

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"sync"
	"testing"
	"time"

	zm "github.com/xx25/go-zmodem"
)

func discardLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// The headers our side of an empty batch puts on the wire, as ZMODEM hex
// headers: "**", ZDLE, 'B', the frame type, four flag bytes and the CRC, all
// in hex digits. They are spelled out so that the tests pin bytes, not our own
// settings read back.
const (
	wireZRQINIT   = "**\x18B00000000000000" // the caller's first bytes; nothing may precede them
	wireZRINITzmo = "**\x18B0100000003"     // CANFDX|CANOVIO
	wireZRINITzap = "**\x18B0100000023"     // the same plus CANFC32, which is what ZedZap adds
	wireZSKIP     = "**\x18B0500000000"     // our answer to a file we do not take
	wireZFIN      = "**\x18B0800000000"     // the end of each half
)

func wireZRINIT(protocol string) string {
	if protocol == "ZAP" {
		return wireZRINITzap
	}
	return wireZRINITzmo
}

// recordingConn keeps everything written to the connection.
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

// answererConfig is the answering mailer's own settings. It is written out
// here and does not go through zmodemConfig: an answerer configured by the
// code under test would agree with whatever that code did.
func answererConfig(protocol string) (*zm.Config, bool) {
	switch protocol {
	case "ZMO":
		return &zm.Config{RecvTimeout: 10 * time.Second, Logger: discardLogger()}, true
	case "ZAP":
		return &zm.Config{MaxBlockSize: 8192, Use32BitCRC: true, RecvTimeout: 10 * time.Second, Logger: discardLogger()}, true
	}
	return nil, false
}

// answerBatch is the answering side of a batch: the caller's half first, then
// its own, in which h offers whatever it has.
//
// It adds no tolerance of its own, so a caller that closes the connection
// where its reply to our ZFIN belongs fails it. It cannot tell a caller that
// answers ZFIN and closes at once from one that waits for us to finish: the
// library treats both as a completed batch.
func answerBatch(ctx context.Context, rw io.ReadWriter, protocol string, h zm.FileHandler) error {
	cfg, ok := answererConfig(protocol)
	if !ok {
		return fmt.Errorf("no driver for negotiated protocol %q", protocol)
	}
	if err := zm.NewSession(rw, h, cfg).Receive(ctx); err != nil {
		return fmt.Errorf("answerer receive: %w", err)
	}
	if err := zm.NewSession(rw, h, cfg).Send(ctx); err != nil {
		return fmt.Errorf("answerer send: %w", err)
	}
	return nil
}

// nothingToOffer is an answering mailer with no mail for the caller.
type nothingToOffer struct{}

func (nothingToOffer) NextFile() *zm.FileOffer { return nil }
func (nothingToOffer) AcceptFile(zm.FileInfo) (io.WriteCloser, int64, error) {
	return nil, 0, zm.ErrSkip
}
func (nothingToOffer) FileProgress(zm.FileInfo, int64)         {}
func (nothingToOffer) FileCompleted(zm.FileInfo, int64, error) {}

// offerOne is an answering mailer with one file for the caller.
type offerOne struct {
	data      []byte
	offered   bool
	completed int
	result    error // how the one file ended, as the sender saw it
}

func (o *offerOne) NextFile() *zm.FileOffer {
	if o.offered {
		return nil
	}
	o.offered = true
	return &zm.FileOffer{
		Name:    "0000ffff.pkt",
		Size:    int64(len(o.data)),
		ModTime: time.Unix(1700000000, 0),
		Reader:  bytes.NewReader(o.data),
	}
}

func (*offerOne) AcceptFile(zm.FileInfo) (io.WriteCloser, int64, error) {
	return nil, 0, zm.ErrSkip
}

func (*offerOne) FileProgress(zm.FileInfo, int64) {}

func (o *offerOne) FileCompleted(_ zm.FileInfo, _ int64, err error) {
	o.completed++
	o.result = err
}

// batchPair connects a caller to an answering mailer over TCP loopback and
// runs the mailer's side with h. Loopback, not net.Pipe: each side writes a
// header before it reads, which an unbuffered pipe turns into a deadlock.
// Both connections are closed when ctx ends, because a deadline alone does
// not stop the library reading.
func batchPair(t *testing.T, ctx context.Context, protocol string, h zm.FileHandler) (caller *recordingConn, mailerDone <-chan error) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })

	done := make(chan error, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			done <- err
			return
		}
		defer conn.Close()
		stop := context.AfterFunc(ctx, func() { conn.Close() })
		defer stop()
		done <- answerBatch(ctx, conn, protocol, h)
	}()

	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	context.AfterFunc(ctx, func() { conn.Close() })
	return &recordingConn{Conn: conn}, done
}

func waitMailer(t *testing.T, ctx context.Context, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("the mailer saw the session end badly: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("the mailer never finished its half of the batch")
	}
}

// checkCallerWire asserts what the calling side wrote. The ZRINIT may be sent
// twice when it crosses the mailer's ZRQINIT, so the headers are looked for,
// not counted.
func checkCallerWire(t *testing.T, protocol string, wrote []byte, wantSkip bool) {
	t.Helper()
	if !bytes.HasPrefix(wrote, []byte(wireZRQINIT)) {
		t.Errorf("the caller's first bytes are %q, want ZRQINIT with nothing before it", clipBytes(wrote, 24))
	}
	if !bytes.Contains(wrote, []byte(wireZRINIT(protocol))) {
		t.Errorf("the caller never sent the %s ZRINIT %q; it wrote %q", protocol, wireZRINIT(protocol), wrote)
	}
	if other := map[string]string{"ZMO": wireZRINITzap, "ZAP": wireZRINITzmo}[protocol]; bytes.Contains(wrote, []byte(other)) {
		t.Errorf("the caller sent the other protocol's ZRINIT %q", other)
	}
	if got := bytes.Contains(wrote, []byte(wireZSKIP)); got != wantSkip {
		t.Errorf("ZSKIP on the wire = %v, want %v; the caller wrote %q", got, wantSkip, wrote)
	}
	if n := bytes.Count(wrote, []byte(wireZFIN)); n < 2 {
		t.Errorf("the caller sent %d ZFIN, want one closing each half", n)
	}
}

func clipBytes(b []byte, n int) []byte {
	if len(b) > n {
		return b[:n]
	}
	return b
}

// An answering mailer that has a file for us offers it in its half of the
// batch. We have nowhere to put it, so it is answered with ZSKIP, and both
// halves still run to their ZFIN: the mailer records a completed session.
// What it does with the skipped file afterwards is up to the mailer.
func TestEmptyBatchDeclinesAnOfferedFile(t *testing.T) {
	for _, protocol := range []string{"ZMO", "ZAP"} {
		t.Run(protocol, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()

			mailer := &offerOne{data: bytes.Repeat([]byte("mail for the caller "), 500)}
			conn, mailerDone := batchPair(t, ctx, protocol, mailer)

			declined, err := emptyBatch(ctx, conn, protocol, discardLogger())
			if err != nil {
				t.Fatalf("our side of the batch failed: %v", err)
			}
			if declined != 1 {
				t.Errorf("declined %d file(s), want the 1 offered", declined)
			}
			waitMailer(t, ctx, mailerDone)

			if mailer.completed != 1 {
				t.Fatalf("the mailer completed %d file(s), want 1", mailer.completed)
			}
			// The bare sentinel is ZSKIP. A receiver that could not create the
			// file (ZFERR) reaches the sender as an error wrapping it.
			if mailer.result != zm.ErrSkip {
				t.Errorf("the mailer's file ended with %v, want a plain skip", mailer.result)
			}
			checkCallerWire(t, protocol, conn.written(), true)
		})
	}
}

// With nothing offered in either direction both halves are a handshake and a
// ZFIN; this is the session every probe of a mailer with no mail for us runs.
func TestEmptyBatchBothSidesEmpty(t *testing.T) {
	for _, protocol := range []string{"ZMO", "ZAP"} {
		t.Run(protocol, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()

			conn, mailerDone := batchPair(t, ctx, protocol, nothingToOffer{})

			declined, err := emptyBatch(ctx, conn, protocol, discardLogger())
			if err != nil {
				t.Fatalf("our side of the batch failed: %v", err)
			}
			if declined != 0 {
				t.Errorf("declined %d file(s) when none was offered", declined)
			}
			waitMailer(t, ctx, mailerDone)
			checkCallerWire(t, protocol, conn.written(), false)
		})
	}
}

// writeRecorder is a connection that reads as closed and keeps what is
// written to it, so a write made before a refusal cannot hide.
type writeRecorder struct{ wrote bytes.Buffer }

func (*writeRecorder) Read([]byte) (int, error)      { return 0, io.EOF }
func (w *writeRecorder) Write(p []byte) (int, error) { return w.wrote.Write(p) }

// Only ZMO and ZAP have settings here. Any other code a peer selects is
// refused before a byte is written.
func TestEmptyBatchRefusesAProtocolItCannotPlay(t *testing.T) {
	for _, protocol := range []string{"", "HYD", "JAN", "DZA", "zap"} {
		if _, ok := zmodemConfig(protocol, nil); ok {
			t.Errorf("zmodemConfig(%q) returned settings", protocol)
		}
		var wire writeRecorder
		if _, err := emptyBatch(context.Background(), &wire, protocol, discardLogger()); err == nil {
			t.Errorf("emptyBatch(%q) did not fail", protocol)
		}
		if wire.wrote.Len() != 0 {
			t.Errorf("emptyBatch(%q) wrote %q before refusing", protocol, wire.wrote.Bytes())
		}
	}
}

// A peer that answers with a byte every so often, and never with a header,
// keeps the library reading: each byte earns a fresh read deadline. The bound
// has to hold all the same, or one such mailer holds a worker for as long as
// it likes.
func TestEmptyBatchIsBoundedAgainstATricklingPeer(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	stopPeer := make(chan struct{})
	defer close(stopPeer)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		tick := time.NewTicker(40 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-stopPeer:
				return
			case <-tick.C:
				if _, err := conn.Write([]byte{'.'}); err != nil {
					return
				}
			}
		}
	}()

	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	const limit = 600 * time.Millisecond
	finished := make(chan error, 1)
	start := time.Now()
	go func() {
		_, err := boundedEmptyBatch(context.Background(), conn, "ZMO", limit, discardLogger())
		finished <- err
	}()

	select {
	case err := <-finished:
		if err == nil {
			t.Fatal("a batch against a peer that never sent a header succeeded")
		}
		if took := time.Since(start); took < limit {
			t.Errorf("gave up after %v, before the %v limit: %v", took, limit, err)
		}
	case <-time.After(limit + 5*time.Second):
		t.Fatalf("still reading %v after a %v limit", time.Since(start), limit)
	}
}
