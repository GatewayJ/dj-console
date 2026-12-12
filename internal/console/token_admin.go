package console

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"time"

	"juicefs-console/internal/filesystem"
	"juicefs-console/internal/postgres/statestore"
)

var errMountTokenRevoked = errors.New("卷 Token 已撤销，请重新签发")

func mountTokenBinding(p filesystem.Profile, uuid string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(p.Name+"\x00"+profileSchemaEndpoint(p)+"\x00"+uuid)))
}

func (s *server) mountTokenRevoked(p filesystem.Profile, uuid string) bool {
	return s.records.MountTokens[mountTokenBinding(p, uuid)].Revoked
}

// The configuration write lock excludes new handshakes and recovery until
// the generation has been committed and old sessions have been removed.
func (s *server) changeMountToken(revoke bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var request struct{ UUID string }
		if !body(w, r, &request) {
			return
		}
		if request.UUID == "" {
			problem(w, 400, "请指定文件系统 UUID")
			return
		}
		p, f, ok := s.loadGuideVolume(w, r)
		if !ok {
			return
		}
		if request.UUID != f.UUID {
			problem(w, 409, "卷已变更，请刷新挂载指南")
			return
		}
		if !revoke {
			if _, _, status, err := s.prepareMount(r.Host, p, f, true); err != nil && !errors.Is(err, errMountTokenRevoked) {
				problem(w, status, err.Error())
				return
			}
		}
		key := mountTokenBinding(p, f.UUID)
		state := statestore.MountTokenState{Generation: rand.Text(), Revoked: revoke}
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		s.mu.Lock()
		current, err := s.lookupLocked(p.Name)
		if err != nil || !current.Equal(p) {
			s.mu.Unlock()
			problem(w, 409, "卷连接已变更，请刷新挂载指南")
			return
		}
		if s.store == nil || s.store.SetMountToken(ctx, key, state) != nil {
			s.mu.Unlock()
			problem(w, 503, "无法保存卷 Token 状态")
			return
		}
		s.records.MountTokens[key] = state
		s.mu.Unlock()
		s.closeMountsIf(func(m *mountSession) bool { return m.setting.Name == p.Name && m.setting.UUID == f.UUID })
		respond(w, 200, map[string]bool{"Revoked": revoke})
	}
}
