package meta

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/url"
	"os"
	"runtime"
	"time"
)

// A local read stream is an optional data channel for an already authenticated
// upgrade. Its TLS connection stays open for the whole lifetime of the slot.
// Neither the volume token nor the worker key is sent over the local socket.
const localReadHeader = "X-Djfs-Local-Read"
const localReadVersion = "1"

func offerLocalRead(u *url.URL) bool {
	if runtime.GOOS != "linux" || u.Scheme != "https" || os.Getenv("DJFS_LOCAL_READ") == "0" {
		return false
	}
	return u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback()
}

type localReadConn struct {
	net.Conn
	control io.ReadWriteCloser
	reader  *bufio.Reader
}

// One small read normally contains both the length and the full attribute
// response. Larger replies still use the standard bounded frame reader.
func (c *localReadConn) Read(b []byte) (int, error) { return c.reader.Read(b) }

func (c *localReadConn) Close() error {
	err := c.Conn.Close()
	_ = c.control.Close()
	return err
}

// The abstract socket name is publicly visible in /proc/net/unix. Derive a
// different proof for each direction using the per-upgrade random secret.
type localTicket [32]byte

func (t *localTicket) derive(label string) []byte {
	h := hmac.New(sha256.New, t[:])
	_, _ = h.Write([]byte(label))
	return h.Sum(nil)
}
func (t *localTicket) address() string {
	return "@djfs-read-" + hex.EncodeToString(t.derive("address"))
}

func (t *localTicket) verify(r io.Reader, role string) error {
	var got [32]byte
	if _, err := io.ReadFull(r, got[:]); err != nil {
		return err
	}
	if !hmac.Equal(got[:], t.derive(role)) {
		return errors.New("invalid local read peer")
	}
	return nil
}

// Zero is reserved as the first opcode after an explicit opt-in by both
// parties. A declined offer resumes the ordinary TLS stream without a retry.
func connectLocalRead(ctx context.Context, control io.ReadWriteCloser) (io.ReadWriteCloser, error) {
	stop := context.AfterFunc(ctx, func() { _ = control.Close() })
	defer stop()
	if _, err := control.Write([]byte{0}); err != nil {
		return nil, err
	}
	var t localTicket
	if _, err := io.ReadFull(control, t[:]); err != nil {
		return nil, err
	}
	if t == (localTicket{}) {
		return control, nil
	}
	d := net.Dialer{Timeout: 500 * time.Millisecond}
	c, err := d.DialContext(ctx, "unix", t.address())
	if err != nil {
		_, err = control.Write([]byte{0})
		return control, err
	}
	stopData := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stopData()
	deadline, _ := ctx.Deadline()
	_ = c.SetDeadline(deadline)
	if _, err = control.Write([]byte{1}); err == nil {
		if _, err = c.Write(t.derive("client")); err == nil {
			err = t.verify(c, "server")
		}
	}
	if err != nil {
		_ = c.Close()
		return nil, err
	}
	_ = c.SetDeadline(time.Time{})
	return &localReadConn{Conn: c, control: control, reader: bufio.NewReaderSize(c, 512)}, nil
}

func acceptLocalRead(ctx context.Context, cancel context.CancelFunc, control net.Conn, reader *bufio.Reader) (net.Conn, error) {
	deadline := time.Now().Add(3 * time.Second)
	_ = control.SetDeadline(deadline)
	defer control.SetDeadline(time.Time{})
	first, err := reader.Peek(1)
	if err != nil || first[0] != 0 {
		return nil, err
	}
	_, _ = reader.Discard(1)
	var t localTicket
	_, _ = rand.Read(t[:])
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Net: "unix", Name: t.address()})
	if err != nil {
		_, err = control.Write(make([]byte, len(t)))
		return nil, err
	}
	defer listener.Close()
	if _, err = control.Write(t[:]); err != nil {
		return nil, err
	}
	use, err := reader.ReadByte()
	if err != nil || use == 0 {
		return nil, err
	}
	if use != 1 {
		return nil, errors.New("invalid local read selection")
	}
	// From selection onward the control connection is only a liveness
	// signal. Closing it must also interrupt Accept and proof verification.
	_ = control.SetDeadline(time.Time{})
	go func() {
		var b [1]byte
		_, _ = control.Read(b[:])
		cancel()
	}()
	stopListener := context.AfterFunc(ctx, func() { _ = listener.Close() })
	defer stopListener()
	_ = listener.SetDeadline(deadline)
	c, err := listener.AcceptUnix()
	if err != nil {
		return nil, err
	}
	stopData := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stopData()
	_ = c.SetDeadline(deadline)
	if err = t.verify(c, "client"); err == nil {
		_, err = c.Write(t.derive("server"))
	}
	if err != nil {
		_ = c.Close()
		return nil, err
	}
	_ = c.SetDeadline(time.Time{})
	return c, nil
}
