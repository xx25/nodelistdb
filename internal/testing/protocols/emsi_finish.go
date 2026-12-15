package protocols

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"time"

	"github.com/xx25/go-emsi"
	zm "github.com/xx25/go-zmodem"

	"github.com/nodelistdb/internal/testing/logging"
)

// emsiFinishTimeout bounds the empty transfer phase. Two ZMODEM turnarounds
// with nothing in them take well under a second on any link; the bound is
// for a peer that stalls.
const emsiFinishTimeout = 20 * time.Second

// FTN mailers never need ZMODEM's terminal autostart: the answerer is already
// waiting for ZRQINIT when the transfer phase starts, and a receiver that logs
// every byte outside a header (Opus-CBCS) records the three bytes of "rz\r" as
// errors. Cleared once for every session this package runs.
func init() { zm.AutoDownloadString = nil }

// finishEMSISession plays out the transfer phase of a session in which we
// have nothing to send, so the remote mailer sees a completed session rather
// than a caller that vanished.
//
// After EMSI the answerer starts the negotiated transfer protocol expecting
// the caller to send first. Closing the socket at that point made mbcico log
// "Zmodem: could not initiate receive" and count the session as failed
// (rc=124), and every other mailer records the equivalent. An empty batch is
// what a mailer with no mail sends: ZRINIT answered by ZFIN, the turnaround,
// and the remote's own batch, in which anything it offers is declined with
// ZSKIP — we advertise pickup, as a mailer does, but have nowhere to put a
// file.
//
// The error is informational: the handshake already proved the mailer, and
// how the session ended is logged, not held against the node.
func finishEMSISession(ctx context.Context, sess *emsi.Session, expectedAddress string) error {
	name := sess.GetSelectedProtocol()
	if name == "" {
		return fmt.Errorf("no transfer protocol negotiated")
	}
	if _, ok := zmodemConfig(name, nil); !ok {
		return fmt.Errorf("no driver for negotiated protocol %s", name)
	}
	conn := sess.HandoffConn()
	if conn == nil {
		return fmt.Errorf("session has no connection")
	}

	declined, err := boundedEmptyBatch(ctx, conn, name, emsiFinishTimeout, transferLogger())
	if err != nil {
		return fmt.Errorf("%s transfer phase: %w", name, err)
	}
	if declined > 0 {
		logging.Debugf("EMSI: %s offered %d file(s) during the empty session; all declined", expectedAddress, declined)
	}

	// Let the remote hang up first. The last thing a ZMODEM sender writes
	// is its "OO" after our ZFIN, and our receiver does not wait for it;
	// closing now would turn that write into a broken pipe on the mailer's
	// side. Reading until it closes, or for a moment, lets it finish.
	_ = conn.SetReadDeadline(time.Now().Add(emsiLingerWindow))
	_, _ = io.Copy(io.Discard, conn)
	return nil
}

// emsiLingerWindow bounds the wait for the remote to close after the
// transfer phase.
const emsiLingerWindow = 1500 * time.Millisecond

// transferLogger routes the transfer library's slog output into our own
// logger at debug level. The alternative — discarding it — makes an
// interop failure in the data phase undiagnosable, which is exactly the
// class of bug this phase exists to avoid causing.
func transferLogger() *slog.Logger {
	if !logging.DebugEnabled() {
		return slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return slog.New(slog.NewTextHandler(logging.DebugWriter(), &slog.HandlerOptions{Level: slog.LevelDebug}))
}

// boundedEmptyBatch runs emptyBatch on conn and makes limit a real bound.
//
// A deadline on the connection is not one. The transfer library sets a fresh
// read deadline before every read, so a peer that trickles one byte every few
// seconds is read for as long as it keeps that up, and the library looks at
// the context only between protocol steps. So when the context expires the
// connection is closed under the session, which ends it at once. Our caller
// closes the connection after us in any case.
func boundedEmptyBatch(ctx context.Context, conn net.Conn, protocol string, limit time.Duration, log *slog.Logger) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	_ = conn.SetDeadline(time.Now().Add(limit))
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop() // runs before cancel, so a batch that finished is not closed under the linger

	declined, err := emptyBatch(ctx, conn, protocol, log)
	if err != nil && ctx.Err() != nil {
		return declined, fmt.Errorf("gave up after %s: %w", limit, err)
	}
	return declined, err
}

// zmodemConfig returns the session settings for the two transfer protocols
// this package can play, by EMSI compatibility code: ZMO is ZMODEM with
// 1024-byte subpackets, ZAP is ZedZap. The second result is false for any
// other code, in whatever case it is written.
//
// The config is always explicit, never nil. The library applies its default
// receive timeout only to a nil config, and a nil config cannot carry a
// logger; a config with a logger and a zero RecvTimeout would switch
// read-deadline management off.
//
// In a batch with no files the only ZedZap setting that reaches the wire is
// Use32BitCRC, as the CANFC32 capability bit of our ZRINIT. The block size,
// the stall timeout and the merged-subpacket detector are the values
// FidoMail's ZedZap driver uses (pkg/xfer/zedzap), kept so that this caller
// announces and would behave as that mailer does.
func zmodemConfig(protocol string, log *slog.Logger) (*zm.Config, bool) {
	switch protocol {
	case "ZMO":
		return &zm.Config{
			RecvTimeout: zm.DefaultRecvTimeout,
			Logger:      log,
		}, true
	case "ZAP":
		return &zm.Config{
			MaxBlockSize:           8192,
			Use32BitCRC:            true,
			RecvTimeout:            zm.DefaultRecvTimeout,
			DataStallTimeout:       60 * time.Second,
			DetectMergedSubpackets: true,
			Logger:                 log,
		}, true
	}
	return nil, false
}

// emptyBatch plays the calling side of a ZMODEM-family batch with nothing to
// send: our own batch first, which is a ZRQINIT answered by the remote's
// ZRINIT and closed with ZFIN, then the remote's batch, in which every file
// offered is skipped. It reports how many files were declined.
//
// The two halves are two sessions on the same connection, as the protocol's
// turnaround is. The receive half is not started when the send half failed:
// the line is in an unknown state, and a second set of headers on top of it
// would only add noise to the remote's log.
func emptyBatch(ctx context.Context, rw io.ReadWriter, protocol string, log *slog.Logger) (declined int, err error) {
	cfg, ok := zmodemConfig(protocol, log)
	if !ok {
		return 0, fmt.Errorf("no driver for negotiated protocol %s", protocol)
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	h := &declineAll{}
	if err := zm.NewSession(rw, h, cfg).Send(ctx); err != nil {
		return 0, fmt.Errorf("send: %w", err)
	}
	if err := zm.NewSession(rw, h, cfg).Receive(ctx); err != nil {
		return h.declined, fmt.Errorf("receive: %w", err)
	}
	return h.declined, nil
}

// declineAll is the file handler of an empty batch: it has no file to offer,
// and it answers every file offered to it with ZSKIP, after which a ZMODEM
// sender moves on to its next file. What the sender then does with the
// skipped file is its own decision. Some keep it queued; others read a skip
// as "already have it" and clear it.
type declineAll struct {
	declined int // files the remote offered and we skipped
}

func (*declineAll) NextFile() *zm.FileOffer { return nil }

func (*declineAll) AcceptFile(zm.FileInfo) (io.WriteCloser, int64, error) {
	return nil, 0, zm.ErrSkip
}

func (*declineAll) FileProgress(zm.FileInfo, int64) {}

// FileCompleted is called once for each file whose header we could read and
// then skipped. We never send a file, so no call comes from our own batch.
func (d *declineAll) FileCompleted(zm.FileInfo, int64, error) { d.declined++ }
