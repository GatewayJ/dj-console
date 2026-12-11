package meta

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A dedicated HTTP/1.1 upgrade keeps the original Token and session binding.
// Each request carries the ordinary MessagePack caller and arguments. Only
// read-only, replayable operations can be encoded. No attribute is cached.
const (
	readProtocol     = "djfs-read-v1"
	maxReadFrame     = 64 << 10
	readFormatHeader = "X-Djfs-Read-Format"
	readFormat       = "2"
	lastLegacyRead   = 2
)

// Format 2 adds bounded, replayable reads and array-encoded responses.
// Operation numbers are stable for both peers. Never add a mutation here.
var readOperations = [...]string{
	1: "GetAttr", 2: "Lookup", 3: "GetXattr", 4: "Access", 5: "GetFacl", 6: "StatFS",
}

func readReplyLimit(op string) int {
	if op == "GetXattr" {
		// Allow the full 64 KiB value plus the MessagePack result fields.
		return maxReadFrame + 1024
	}
	return maxReadFrame
}

func readOpcode(op string) byte {
	for code, name := range readOperations {
		if name == op {
			return byte(code)
		}
	}
	return 0
}

type mountReadStream struct {
	mu       sync.Mutex
	conn     io.ReadWriteCloser
	retry    time.Time
	extended bool
	request  rpcBody
	slot     int
	extra    []mountReadStream
}

// Older Consoles advertise only ReadStream. Do not allocate sockets until
// callers actually contend for the first stream.
func newMountReadStream(n int) *mountReadStream {
	s := &mountReadStream{}
	if n > 1 {
		s.extra = make([]mountReadStream, min(n, 16)-1)
		for i := range s.extra {
			s.extra[i].slot = i + 1
		}
	}
	return s
}

func (s *mountReadStream) close() {
	for i := range s.extra {
		s.extra[i].close()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.conn != nil {
		_ = s.conn.Close()
		s.conn = nil
	}
}

func (s *mountReadStream) dial(ctx context.Context, m *rpcMeta) (io.ReadWriteCloser, time.Duration) {
	rt := m.client.Transport
	if rt == nil {
		rt = http.DefaultTransport
	}
	base, ok := rt.(*http.Transport)
	if !ok {
		return nil, time.Minute
	}
	t := base.Clone()
	t.Protocols = new(http.Protocols)
	t.Protocols.SetHTTP1(true)
	t.ForceAttemptHTTP2 = false
	t.TLSNextProto = nil
	if t.TLSClientConfig != nil {
		// Clone may already carry ALPN settings from the HTTP/2 handshake.
		t.TLSClientConfig.NextProtos = []string{"http/1.1"}
	}
	defer t.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, m.endpoint+m.id+"read-stream", nil)
	if err != nil {
		return nil, time.Minute
	}
	req.Header.Set("Authorization", "Bearer "+m.token)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", readProtocol)
	req.Header.Set(readFormatHeader, readFormat)
	local := offerLocalRead(req.URL)
	direct := !local && req.URL.Scheme == "https" && os.Getenv("DJFS_DIRECT_READ") != "0"
	if local {
		req.Header.Set(localReadHeader, localReadVersion)
	} else if direct {
		req.Header.Set(directReadHeader, directReadVersion)
	}
	if s.slot != 0 {
		req.Header.Set("X-Djfs-Read-Slot", strconv.Itoa(s.slot))
	}
	res, err := t.RoundTrip(req)
	if err != nil {
		return nil, time.Second
	}
	if rw, ok := upgradedRead(res); ok {
		s.extended = res.Header.Get(readFormatHeader) == readFormat
		if s.extended && res.TLS != nil {
			var conn io.ReadWriteCloser = rw
			if local && res.Header.Get(localReadHeader) == localReadVersion {
				conn, err = connectLocalRead(ctx, rw)
			} else if port := res.Header.Get(directReadHeader); direct && port != "" {
				conn, err = connectDirectRead(ctx, t, rw, req.URL.Hostname(), port)
			}
			if err != nil {
				_ = rw.Close()
				return nil, time.Second
			}
			return conn, 0
		}
		return rw, 0
	}
	res.Body.Close()
	// A previous connection can still be draining, or the Console may
	// be recovering a session. Do not suppress a supported stream for a minute.
	if res.StatusCode == http.StatusConflict || res.StatusCode >= 500 {
		return nil, time.Second
	}
	return nil, time.Minute
}

// Excess concurrent calls take the normal HTTP path. On EOF, an
// unsupported proxy, or an incomplete reply, only these safe reads fall back
// to the existing authenticated RPC and recovery logic.
func (s *mountReadStream) try(ctx context.Context, m *rpcMeta, op string, payload mountPayload) *http.Response {
	code := readOpcode(op)
	if code == 0 || len(payload.raw) > maxReadFrame {
		return nil
	}
	// During a primary upgrade backoff reuse any established alternate
	// connection, without sending more upgrades to an unsupported proxy.
	establishedOnly := false
	if s.mu.TryLock() {
		if s.conn != nil || !time.Now().Before(s.retry) {
			return s.exchange(ctx, m, code, payload)
		}
		s.mu.Unlock()
		establishedOnly = true
	}
	for i := range s.extra {
		other := &s.extra[i]
		if !other.mu.TryLock() {
			continue
		}
		if other.conn == nil && (establishedOnly || time.Now().Before(other.retry)) {
			other.mu.Unlock()
			continue
		}
		return other.exchange(ctx, m, code, payload)
	}
	return nil
}

// The caller owns the slot lock until this request has received its reply.
func (s *mountReadStream) exchange(ctx context.Context, m *rpcMeta, code byte, payload mountPayload) *http.Response {
	defer s.mu.Unlock()
	if s.conn == nil {
		if m.ctx.Err() != nil || ctx.Err() != nil {
			return nil
		}
		var delay time.Duration
		s.conn, delay = s.dial(ctx, m)
		if s.conn == nil {
			if ctx.Err() == nil {
				s.retry = time.Now().Add(delay)
			}
			return nil
		}
	}
	if code > lastLegacyRead && !s.extended {
		return nil
	}
	// One writer owns this slot through the response. Encode directly
	// behind the frame header, and retain only small request buffers.
	buf := &s.request
	buf.Reset()
	buf.Grow(512)
	buf.Write([]byte{code, 0, 0, 0, 0})
	err := payload.encode(buf, s.extended)
	frame := buf.Bytes()
	if buf.Cap() > 4096 {
		s.request = rpcBody{}
	}
	if err != nil || len(frame)-5 > maxReadFrame {
		return nil
	}
	binary.BigEndian.PutUint32(frame[1:5], uint32(len(frame)-5))
	conn := s.conn
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	reply := readReplies.Get().(*readBody)
	err = reply.exchange(conn, frame)
	if !stop() || err != nil {
		_ = reply.Close()
		_ = conn.Close()
		s.conn = nil
		return nil
	}
	return &reply.response
}

// A caller may still be decoding after another request acquires this slot.
// Keep ownership of the reply until the RPC releases its response body.
type readBody struct {
	bytes.Reader
	response http.Response
	small    [512]byte
}

var readReplies = sync.Pool{New: func() any {
	body := new(readBody)
	body.response = http.Response{StatusCode: http.StatusOK, Body: body}
	return body
}}

func (b *readBody) Close() error {
	b.Reset(nil)
	readReplies.Put(b)
	return nil
}

// Requests start with an opcode and a big-endian uint32 payload length.
// Replies start with just the length. There is one outstanding call per stream.
func (b *readBody) exchange(conn io.ReadWriter, frame []byte) error {
	if _, err := conn.Write(frame); err != nil {
		return err
	}
	if _, err := io.ReadFull(conn, b.small[:4]); err != nil {
		return err
	}
	n := binary.BigEndian.Uint32(b.small[:4])
	if n == 0 || n > uint32(readReplyLimit(readOperations[frame[0]])) {
		return io.ErrUnexpectedEOF
	}
	reply := b.small[:]
	if n > uint32(len(reply)) {
		reply = make([]byte, n)
	}
	if _, err := io.ReadFull(conn, reply[:n]); err != nil {
		return err
	}
	b.Reset(reply[:n:n])
	return nil
}

type readResponse struct {
	failed  bool
	compact bool
	bytes.Buffer
	header http.Header
	status int
}

func (r *readResponse) Header() http.Header    { return r.header }
func (r *readResponse) WriteHeader(status int) { r.status = status }

func upgradedRead(res *http.Response) (io.ReadWriteCloser, bool) {
	c, ok := res.Body.(io.ReadWriteCloser)
	return c, ok && res.StatusCode == http.StatusSwitchingProtocols && strings.EqualFold(res.Header.Get("Upgrade"), readProtocol)
}

func validReadUpgrade(req *http.Request) bool {
	return req.Method == http.MethodPost && req.ContentLength == 0 &&
		strings.EqualFold(req.Header.Get("Connection"), "Upgrade") &&
		strings.EqualFold(req.Header.Get("Upgrade"), readProtocol)
}

func writeReadUpgrade(w io.Writer, headers string) error {
	_, err := io.WriteString(w, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: "+readProtocol+"\r\n"+headers+"\r\n")
	return err
}

func (h mountWorkerHandler) serveReadStream(out http.ResponseWriter, req *http.Request) {
	if !validReadUpgrade(req) {
		http.Error(out, "invalid read stream request", http.StatusBadRequest)
		return
	}
	conn, rw, err := http.NewResponseController(out).Hijack()
	if err != nil {
		http.Error(out, "read stream unavailable", http.StatusBadRequest)
		return
	}
	defer conn.Close()
	ctx, cancel := context.WithCancel(h.w.ctx)
	defer cancel()
	// Shutdown cancels operations before it waits for the session lock.
	// Bind that signal once for all frames while keeping worker revocation
	// and peer disconnection as independent cancellation sources.
	if h.w.operations != nil {
		stopOperations := context.AfterFunc(h.w.operations, cancel)
		defer stopOperations()
	}
	control := conn
	stop := context.AfterFunc(ctx, func() { _ = control.Close() })
	defer stop()
	extended := req.Header.Get(readFormatHeader) == readFormat
	var negotiated string
	if extended {
		negotiated = readFormatHeader + ": " + readFormat + "\r\n"
	}
	local := extended && runtime.GOOS == "linux" && req.Header.Get(localReadHeader) == localReadVersion
	direct := extended && !local && h.direct != nil && req.Header.Get(directReadHeader) == directReadVersion
	if local {
		negotiated += localReadHeader + ": " + localReadVersion + "\r\n"
	} else if direct {
		negotiated += directReadHeader + ": " + h.direct.port + "\r\n"
	}
	if err := writeReadUpgrade(conn, negotiated); err != nil {
		return
	}
	if local {
		data, err := acceptLocalRead(ctx, cancel, control, rw.Reader)
		if err != nil {
			return
		}
		if data != nil {
			conn = data
			rw.Reader.Reset(data)
		}
	} else if direct {
		peer, err := h.direct.accept(ctx, cancel, control, rw.Reader)
		if err != nil {
			return
		}
		if peer != nil {
			conn = peer.Conn
			rw.Reader = peer.reader
		}
	}
	active := &h.w.activity.proxy
	if conn != control {
		if local {
			active = &h.w.activity.local
		} else {
			active = &h.w.activity.direct
		}
	}
	active.Add(1)
	defer active.Add(-1)
	if conn != control {
		defer conn.Close()
		stopData := context.AfterFunc(ctx, func() { _ = conn.Close() })
		defer stopData()
	}
	// Continue reading while the native operation runs so peer EOF cancels
	// its context and releases the lease even if the driver is still busy.
	frames := make(chan readFrame)
	_ = conn.SetReadDeadline(time.Now().Add(45 * time.Second))
	go func() {
		defer close(frames)
		defer cancel()
		// The unbuffered send cannot complete until the previous frame is
		// done. Alternate two small buffers so the reader can still detect EOF
		// and cancel an in-flight operation without overwriting its input.
		var inputs [2][512]byte
		var next int
		var header [5]byte
		for {
			if _, err := io.ReadFull(rw.Reader, header[:]); err != nil {
				return
			}
			n := binary.BigEndian.Uint32(header[1:])
			code := header[0]
			if code == 0 || int(code) >= len(readOperations) || (!extended && code > lastLegacyRead) || n == 0 || n > maxReadFrame {
				return
			}
			frame := readFrame{op: readOperations[code]}
			if n <= uint32(len(inputs[0])) {
				frame.data = inputs[next][:n:n]
				next ^= 1
			} else {
				frame.data = make([]byte, n)
			}
			if _, err := io.ReadFull(rw.Reader, frame.data); err != nil {
				return
			}
			select {
			case frames <- frame:
			case <-ctx.Done():
				return
			}
		}
	}()
	reply := &readStreamCodec{readResponse: readResponse{header: make(http.Header), compact: extended}}
	for frame := range frames {
		// The idle deadline applies between operations, never to a native query.
		_ = conn.SetReadDeadline(time.Time{})
		if !h.handleReadFrame(ctx, frame, reply) {
			return
		}
		_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		if _, err := conn.Write(reply.Bytes()); err != nil {
			return
		}
		_ = conn.SetReadDeadline(time.Now().Add(45 * time.Second))
	}
}

type readFrame struct {
	op   string
	data []byte
}

func (h mountWorkerHandler) handleReadFrame(ctx context.Context, frame readFrame, reply *readStreamCodec) (success bool) {
	if ctx.Err() != nil {
		return false
	}
	release, ok := h.lease.track(ctx)
	if !ok {
		return false
	}
	defer release()
	reply.Reset()
	reply.failed = false
	if h.w.activity.volume != nil {
		start := time.Now()
		defer func() { h.w.activity.observe(frame.op, start, reply.failed || !success) }()
	}
	reply.status = http.StatusOK
	clear(reply.header)
	reply.Write([]byte{0, 0, 0, 0})
	reply.input.Reset(frame.data)
	reply.decoder.Reset(&reply.input)
	h.w.serveOperation(ctx, &reply.readResponse, frame.op, &reply.decoder, nil, nil)
	if len(frame.data) > 4096 {
		reply.releaseInput()
	}
	if reply.status != http.StatusOK || reply.Len() <= 4 || reply.Len()-4 > readReplyLimit(frame.op) {
		return false
	}
	binary.BigEndian.PutUint32(reply.Bytes(), uint32(reply.Len()-4))
	return true
}
