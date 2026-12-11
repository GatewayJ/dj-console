package meta

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	directReadHeader  = "X-Djfs-Direct-Read"
	directReadVersion = "1"
	directReadPath    = "/djfs/read-stream"
)

// The public listener can only attach a TLS connection to an authenticated
// Console upgrade. It has no worker routes, pool access or mount credentials.
type directReads struct {
	port    string
	pending sync.Map // single-use bearer credential -> *readOffer
}

// Only the original control channel carries the random secret. A service
// with a valid certificate on the wrong port cannot impersonate this worker
// by returning 101 or forwarding the ticket to a different TLS connection.
type directTicket [32]byte

func (t *directTicket) key() string {
	digest := sha256.Sum256(t[:])
	return base64.RawURLEncoding.EncodeToString(digest[:])
}

func (t *directTicket) proof(state *tls.ConnectionState) string {
	if state == nil {
		return ""
	}
	binding, err := state.ExportKeyingMaterial("EXPORTER-djfs-read-v1", nil, 32)
	if err != nil {
		return ""
	}
	mac := hmac.New(sha256.New, t[:])
	_, _ = mac.Write(binding)
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func (t *directTicket) valid(res *http.Response) bool {
	proof := t.proof(res.TLS)
	return proof != "" && hmac.Equal([]byte(proof), []byte(res.Header.Get(directReadHeader)))
}

type readOffer struct {
	ticket   directTicket
	ctx      context.Context
	accepted chan directPeer
}

type directPeer struct {
	net.Conn
	reader *bufio.Reader
}

func (s *MountServer) ListenReadTLS(addr, cert, key string) error {
	pair, err := tls.LoadX509KeyPair(cert, key)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	s.direct = &directReads{port: strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)}
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	site := &http.Server{
		Handler: s.direct, Protocols: protocols,
		ReadHeaderTimeout: 4 * time.Second, WriteTimeout: 4 * time.Second,
		MaxHeaderBytes: 4096,
		TLSConfig:      &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{pair}},
	}
	site.SetKeepAlivesEnabled(false)
	context.AfterFunc(s.ctx, func() { _ = site.Close() })
	go func() {
		if err := site.ServeTLS(ln, "", ""); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Errorf("Metadata read listener: %v", err)
		}
	}()
	return nil
}

func (d *directReads) ServeHTTP(out http.ResponseWriter, r *http.Request) {
	key, bearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !bearer || r.TLS == nil || r.URL.Path != directReadPath || !validReadUpgrade(r) {
		http.Error(out, "invalid read upgrade", http.StatusBadRequest)
		return
	}
	p, ok := d.pending.LoadAndDelete(key)
	if !ok {
		http.Error(out, "invalid read credential", http.StatusUnauthorized)
		return
	}
	offer := p.(*readOffer)
	proof := offer.ticket.proof(r.TLS)
	if proof == "" || offer.ctx.Err() != nil {
		http.Error(out, "read upgrade unavailable", http.StatusForbidden)
		return
	}
	conn, rw, err := http.NewResponseController(out).Hijack()
	if err != nil {
		return
	}
	deadline, _ := offer.ctx.Deadline()
	_ = conn.SetWriteDeadline(deadline)
	if err := writeReadUpgrade(conn, directReadHeader+": "+proof+"\r\n"); err == nil {
		_ = conn.SetWriteDeadline(time.Time{})
		select {
		case offer.accepted <- directPeer{conn, rw.Reader}:
			return // The original control handler now owns the socket.
		case <-offer.ctx.Done():
		}
	}
	_ = conn.Close()
}

// A zero opcode explicitly requests a ticket. If either peer or a proxy
// ignores negotiation the first ordinary frame remains intact.
func (d *directReads) accept(ctx context.Context, cancel context.CancelFunc, control net.Conn, r *bufio.Reader) (*directPeer, error) {
	deadline := time.Now().Add(3 * time.Second)
	_ = control.SetDeadline(deadline)
	defer control.SetDeadline(time.Time{})
	first, err := r.Peek(1)
	if err != nil || first[0] != 0 {
		return nil, err
	}
	_, _ = r.Discard(1)
	var ticket directTicket
	_, _ = rand.Read(ticket[:])
	key := ticket.key()
	wait, stop := context.WithDeadline(ctx, deadline)
	defer stop()
	offer := &readOffer{ctx: wait, ticket: ticket, accepted: make(chan directPeer)}
	d.pending.Store(key, offer)
	defer d.pending.Delete(key)
	if _, err = control.Write(ticket[:]); err != nil {
		return nil, err
	}
	choice, err := r.ReadByte()
	if err != nil || choice == 0 {
		return nil, err
	}
	if choice != 1 {
		return nil, errors.New("invalid direct read selection")
	}
	select {
	case peer := <-offer.accepted:
		_ = control.SetDeadline(time.Time{})
		go func() { _, _ = r.ReadByte(); cancel() }()
		return &peer, nil
	case <-wait.Done():
		return nil, wait.Err()
	}
}

type directReadConn struct {
	io.ReadWriteCloser
	control io.ReadWriteCloser
}

func (d *directReadConn) Close() error {
	err := d.ReadWriteCloser.Close()
	_ = d.control.Close()
	return err
}

// Dial only the authenticated Console hostname with its usual TLS trust
// settings. A fresh request keeps the volume token off the second listener.
func connectDirectRead(ctx context.Context, t *http.Transport, control io.ReadWriteCloser, hostname, port string) (io.ReadWriteCloser, error) {
	number, err := strconv.ParseUint(port, 10, 16)
	if err != nil || number == 0 {
		return control, nil
	}
	stop := context.AfterFunc(ctx, func() { _ = control.Close() })
	defer stop()
	if _, err := control.Write([]byte{0}); err != nil {
		return nil, err
	}
	var ticket directTicket
	if _, err := io.ReadFull(control, ticket[:]); err != nil {
		return nil, err
	}
	u := url.URL{Scheme: "https", Host: net.JoinHostPort(hostname, port), Path: directReadPath}
	dial, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(dial, http.MethodPost, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+ticket.key())
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", readProtocol)
	if res, err := t.RoundTrip(req); err == nil {
		if data, ok := upgradedRead(res); ok && ticket.valid(res) {
			if _, err := control.Write([]byte{1}); err != nil {
				_ = data.Close()
				return nil, err
			}
			return &directReadConn{data, control}, nil
		}
		_ = res.Body.Close()
	}
	// Unreachable service, bad certificate or rejected ticket. Reuse the
	// existing authenticated HTTPS connection, including its original slot.
	_, err = control.Write([]byte{0})
	return control, err
}
