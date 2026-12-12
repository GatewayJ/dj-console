package meta

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"strings"
	"syscall"
	"time"
)

const (
	reconnectMinDelay = 100 * time.Millisecond
	reconnectMaxDelay = 2 * time.Second
)

// Every caller waits for the same authenticated worker probe. A probe never
// creates a JuiceFS session or changes the mount's original ID.
type reconnectAttempt struct {
	done chan struct{}
	err  error
}

func (m *rpcMeta) reconnect(start bool) *reconnectAttempt {
	if m.id == "" || m.ctx == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if start && m.reconnecting == nil && m.ctx.Err() == nil {
		m.reconnecting = &reconnectAttempt{done: make(chan struct{})}
		go m.probeWorker(m.reconnecting)
	}
	return m.reconnecting
}

func waitWorker(ctx context.Context, attempt *reconnectAttempt) error {
	if attempt == nil {
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-attempt.done:
		return attempt.err
	}
}

func (m *rpcMeta) probeWorker(attempt *reconnectAttempt) {
	defer func() {
		m.mu.Lock()
		m.reconnecting = nil
		close(attempt.done)
		m.mu.Unlock()
	}()
	for delay := reconnectMinDelay; ; delay = min(reconnectMaxDelay, delay*2) {
		select {
		case <-m.ctx.Done():
			attempt.err = context.Cause(m.ctx)
			return
		case <-time.After(delay/2 + rand.N(delay/2)):
		}
		ctx, stop := context.WithTimeout(m.ctx, 5*time.Second)
		attempt.err = m.probeOnce(ctx)
		stop()
		if attempt.err == nil || !transientMountError(attempt.err) && !errors.Is(attempt.err, context.DeadlineExceeded) {
			return
		}
	}
}

func (m *rpcMeta) probeOnce(ctx context.Context) error {
	res, err := m.postOnce(ctx, m.id+"recover", nil)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	var reply struct{ ID string }
	if err := json.NewDecoder(io.LimitReader(res.Body, 4096)).Decode(&reply); err != nil {
		return err
	}
	if reply.ID+"/" != m.id {
		err := rpcHTTPError{operation: "recover", status: http.StatusGone}
		if m.terminate != nil {
			m.terminate(err)
		}
		return err
	}
	return nil
}

func transientMountError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	var reply rpcHTTPError
	if errors.As(err, &reply) {
		switch reply.status {
		case http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			return true
		}
		return false
	}
	var op *net.OpError
	var dns *net.DNSError
	return errors.As(err, &op) || errors.As(err, &dns) || errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE)
}

// A dial failure precedes any HTTP request bytes. The Console marks its own
// refusal before dispatch explicitly. An ordinary proxy 502/503 is ambiguous.
func notDispatched(err error) bool {
	var op *net.OpError
	var reply rpcHTTPError
	return errors.As(err, &op) && op.Op == "dial" || errors.As(err, &reply) && reply.unsent
}

// POSIX Open/Close update per-session file references. Read, Readdir and
// ReadLink may update atime. Leave them under the same rule as every mutation.
// NextEvent carries a cursor and EventResult has idempotent acknowledgement.
func replayableMountCall(op string) bool {
	switch op {
	case "GetAttr", "Lookup", "Access", "CheckSetAttr", "StatFS", "GetParents", "GetPaths",
		"GetXattr", "ListXattr", "GetFacl", "Getlk", "ListLocks", "Status", "GetSession", "ListSessions", "ReadQuota",
		"NextEvent", "EventResult", "NewSession", "sts":
		return true
	}
	return false
}

func (m *rpcMeta) post(ctx context.Context, path string, data []byte) (*http.Response, error) {
	return m.postPayload(ctx, path, mountPayload{raw: data})
}

func (p *mountPayload) sendHTTP(ctx context.Context, m *rpcMeta, path string) (*http.Response, error) {
	if p.who != nil {
		body, err := encodeMountRequest(*p.who, p.arg)
		if err != nil {
			return nil, err
		}
		p.raw, p.who = body, nil
	}
	return m.postOnce(ctx, path, p.raw)
}

func (m *rpcMeta) postPayload(ctx context.Context, path string, payload mountPayload) (*http.Response, error) {
	if m.id == "" || m.ctx == nil {
		return payload.sendHTTP(ctx, m, path)
	}
	op, _, _ := strings.Cut(strings.TrimPrefix(path, m.id), "?")
	replayed := false
	for {
		if cause := context.Cause(m.ctx); cause != nil {
			return nil, cause
		}
		if err := waitWorker(ctx, m.reconnect(false)); err != nil {
			return nil, err
		}
		if m.reads != nil && !replayed {
			if res := m.reads.try(ctx, m, op, payload); res != nil {
				return res, nil
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		res, err := payload.sendHTTP(ctx, m, path)
		if err == nil || ctx.Err() != nil || !transientMountError(err) {
			return res, err
		}
		attempt := m.reconnect(true)
		if !notDispatched(err) {
			if replayed || !replayableMountCall(op) {
				return nil, err
			}
			replayed = true
		}
		if err := waitWorker(ctx, attempt); err != nil {
			return nil, err
		}
		m.rpcRetries.Add(1)
	}
}
