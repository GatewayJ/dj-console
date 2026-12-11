//go:build linux

package meta

import (
	"bufio"
	"context"
	"crypto/rand"
	"io"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Drive the other end of the handshake independently. The fake peer has a
// long deadline so a missing cancellation cannot pass by hitting a timeout.
func localHandshakePeer(t *testing.T, client bool) (net.Conn, context.CancelFunc, func()) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	control, peer := net.Pipe()
	t.Cleanup(func() {
		cancel()
		_ = control.Close()
		_ = peer.Close()
	})
	require.NoError(t, peer.SetDeadline(time.Now().Add(10*time.Second)))
	type result struct {
		conn io.ReadWriteCloser
		err  error
	}
	done := make(chan result, 1)
	go func() {
		var conn io.ReadWriteCloser
		var err error
		if client {
			conn, err = connectLocalRead(ctx, control)
		} else {
			conn, err = acceptLocalRead(ctx, cancel, control, bufio.NewReader(control))
		}
		done <- result{conn, err}
	}()
	return peer, cancel, func() {
		t.Helper()
		select {
		case got := <-done:
			if got.conn != nil {
				_ = got.conn.Close()
				t.Fatal("accepted an incomplete or invalid local handshake")
			}
			require.Error(t, got.err)
			if e, ok := got.err.(net.Error); ok && e.Timeout() {
				t.Fatalf("handshake ended only at the socket deadline: %v", got.err)
			}
		case <-time.After(time.Second):
			t.Fatal("handshake did not terminate promptly")
		}
	}
}

func writeHandshakeBytes(t *testing.T, c net.Conn, p []byte) {
	t.Helper()
	n, err := c.Write(p)
	require.NoError(t, err)
	require.Equal(t, len(p), n)
}

func TestDJFSLocalReadClientHandshakeFailure(t *testing.T) {
	for _, action := range []string{"cancel-ticket", "cancel-proof", "proof-eof", "reflected-proof"} {
		t.Run(action, func(t *testing.T) {
			peer, cancel, check := localHandshakePeer(t, true)
			var selection [1]byte
			_, err := io.ReadFull(peer, selection[:])
			require.NoError(t, err)
			require.Zero(t, selection[0])
			if action == "cancel-ticket" {
				cancel()
				check()
				return
			}
			var ticket localTicket
			_, err = rand.Read(ticket[:])
			require.NoError(t, err)
			listener, err := net.ListenUnix("unix", &net.UnixAddr{Net: "unix", Name: ticket.address()})
			require.NoError(t, err)
			defer listener.Close()
			require.NoError(t, listener.SetDeadline(time.Now().Add(5*time.Second)))
			writeHandshakeBytes(t, peer, ticket[:])
			_, err = io.ReadFull(peer, selection[:])
			require.NoError(t, err)
			require.Equal(t, byte(1), selection[0])
			data, err := listener.AcceptUnix()
			require.NoError(t, err)
			defer data.Close()
			require.NoError(t, data.SetDeadline(time.Now().Add(5*time.Second)))
			require.NoError(t, ticket.verify(data, "client"))
			switch action {
			case "cancel-proof":
				cancel()
			case "proof-eof":
				writeHandshakeBytes(t, data, ticket.derive("server")[:1])
				require.NoError(t, data.Close())
			case "reflected-proof":
				writeHandshakeBytes(t, data, ticket.derive("client"))
			}
			check()
		})
	}
}

func TestDJFSLocalReadServerHandshakeFailure(t *testing.T) {
	for _, action := range []string{"invalid-selection", "selection-eof", "control-eof-at-accept",
		"control-eof-at-proof", "cancel-proof", "proof-eof", "reflected-proof"} {
		t.Run(action, func(t *testing.T) {
			peer, cancel, check := localHandshakePeer(t, false)
			writeHandshakeBytes(t, peer, []byte{0})
			var ticket localTicket
			_, err := io.ReadFull(peer, ticket[:])
			require.NoError(t, err)
			require.NotEqual(t, localTicket{}, ticket)
			switch action {
			case "invalid-selection":
				writeHandshakeBytes(t, peer, []byte{2})
			case "selection-eof":
				require.NoError(t, peer.Close())
			case "control-eof-at-accept":
				writeHandshakeBytes(t, peer, []byte{1})
				require.NoError(t, peer.Close())
			default:
				data, err := net.DialTimeout("unix", ticket.address(), 2*time.Second)
				require.NoError(t, err)
				defer data.Close()
				require.NoError(t, data.SetDeadline(time.Now().Add(5*time.Second)))
				writeHandshakeBytes(t, peer, []byte{1})
				if action == "reflected-proof" {
					writeHandshakeBytes(t, data, ticket.derive("server"))
				} else {
					writeHandshakeBytes(t, data, ticket.derive("client")[:1])
					switch action {
					case "control-eof-at-proof":
						require.NoError(t, peer.Close())
					case "cancel-proof":
						cancel()
					case "proof-eof":
						require.NoError(t, data.Close())
					}
				}
			}
			check()
		})
	}
}
