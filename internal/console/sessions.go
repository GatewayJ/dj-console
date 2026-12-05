package console

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"time"
)

func (s *server) login(name, password string) (string, bool) {
	got := sha256.Sum256([]byte(password))
	if subtle.ConstantTimeCompare(got[:], s.passwordHash[:]) != 1 || name != s.admin {
		return "", false
	}
	key := rand.Text()
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for id, expiry := range s.sessions {
		if !expiry.After(now) {
			delete(s.sessions, id)
		}
	}
	s.sessions[sha256.Sum256([]byte(key))] = now.Add(8 * time.Hour)
	return key, true
}
