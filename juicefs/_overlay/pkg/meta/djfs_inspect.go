package meta

import (
	"context"
	"errors"
	"net/http"
	"syscall"
)

// Inspection commands open a metadata client without creating a FUSE session.
// Keep their read-only operations explicit and independent of the mount session.
func (w *worker) inspect(ctx Context, out http.ResponseWriter, r *http.Request, method string) bool {
	switch method {
	case "DumpMetaV2":
		w.serveBinaryDump(ctx, out, r)
		return true
	case "ScanChangelog":
		w.serveChangelog(ctx, out, r)
		return true
	case "Status":
		return serveTyped(out, r, func(more bool) statusReply {
			var reply statusReply
			if Status(ctx, w.native, more, &reply.Sections) != nil {
				reply.Failed = true
				return reply
			}
			// Status removes secrets, but still includes the database's storage
			// endpoint and access key ID. Use the same endpoint as the mount.
			reply.Sections.Setting.Bucket = w.init.ClientBucket
			reply.Sections.Setting.AccessKey = ""
			reply.Sections.Setting.SecretKey = ""
			reply.Sections.Setting.SessionToken = ""
			reply.Sections.Setting.EncryptKey = ""
			return reply
		})
	case "GetSession":
		return serveTyped(out, r, func(a sessionQuery) sessionReply {
			s, err := w.native.GetSession(a.ID, a.Detail)
			translateSessionLocks(s, nativeLock, wireValues)
			return sessionReply{s, err != nil}
		})
	case "ListSessions":
		return serveTyped(out, r, func(_ bool) sessionsReply {
			sessions, err := w.native.ListSessions()
			return sessionsReply{sessions, err != nil}
		})
	case "ReadQuota":
		return serveTyped(out, r, func(a quotaQuery) quotaReply {
			if !readOnlyQuota(a.Command) {
				return quotaReply{Failed: true}
			}
			qs := make(map[string]*Quota)
			err := w.native.HandleQuota(ctx, a.Command, a.Key, a.Type, qs, a.Strict, false, false)
			return quotaReply{qs, err != nil}
		})
	}
	return false
}

type statusReply struct {
	Sections Sections
	Failed   bool
}

func (m *rpcMeta) status(ctx context.Context, more bool, sections *Sections) error {
	var reply statusReply
	if err := m.call(ctx, "Status", more, &reply); err != nil {
		return err
	}
	if reply.Failed {
		return errors.New("cannot read volume status")
	}
	if sections != nil {
		*sections = reply.Sections
	}
	return nil
}

type sessionQuery struct {
	ID     uint64
	Detail bool
}
type sessionReply struct {
	Session *Session
	Failed  bool
}
type sessionsReply struct {
	Sessions []*Session
	Failed   bool
}

func translateSessionLocks(s *Session, from, to flagValues) {
	if s == nil {
		return
	}
	for _, lock := range s.Plocks {
		for i := range lock.Records {
			record := &lock.Records[i]
			record.Type = translateValue(record.Type, from, to)
		}
	}
}
func (m *rpcMeta) GetSession(id uint64, detail bool) (*Session, error) {
	var reply sessionReply
	if err := m.call(m.ctx, "GetSession", sessionQuery{id, detail}, &reply); err != nil {
		return nil, err
	}
	if reply.Failed {
		return nil, errors.New("cannot read volume session")
	}
	translateSessionLocks(reply.Session, wireValues, nativeLock)
	return reply.Session, nil
}
func (m *rpcMeta) ListSessions() ([]*Session, error) {
	var reply sessionsReply
	if err := m.call(m.ctx, "ListSessions", true, &reply); err != nil {
		return nil, err
	}
	if reply.Failed {
		return nil, errors.New("cannot list volume sessions")
	}
	return reply.Sessions, nil
}

func readOnlyQuota(cmd uint8) bool {
	return cmd == QuotaList || cmd == QuotaGet || cmd == QuotaCheck
}

type quotaQuery struct {
	Command uint8
	Key     string
	Type    uint32
	Strict  bool
}
type quotaReply struct {
	Quotas map[string]*Quota
	Failed bool
}

func (m *rpcMeta) HandleQuota(ctx Context, cmd uint8, key string, typ uint32, qs map[string]*Quota, strict, repair, create bool) error {
	if !readOnlyQuota(cmd) || repair || create {
		return syscall.ENOTSUP
	}
	var reply quotaReply
	if err := m.call(ctx, "ReadQuota", quotaQuery{cmd, key, typ, strict}, &reply); err != nil {
		return err
	}
	if reply.Failed {
		return errors.New("cannot read volume quota")
	}
	for k, q := range reply.Quotas {
		qs[k] = q
	}
	return nil
}
