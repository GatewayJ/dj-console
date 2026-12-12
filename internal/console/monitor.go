package console

import (
	"context"
	"encoding/json"
	"time"

	"juicefs-console/internal/filesystem"
	"juicefs-console/internal/jfsclient"
)

func (s *server) sample(profile filesystem.Profile, b []byte) {
	var st struct {
		Stat     struct{ UsedSpace, UsedInodes uint64 }
		Sessions []json.RawMessage
	}
	if json.Unmarshal(b, &st) != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	current, err := s.lookupLocked(profile.Name)
	if err != nil || !current.Equal(profile) {
		return
	}
	name := profile.Name
	stamp := time.Now().Truncate(time.Minute)
	point := [4]int64{stamp.Unix(), int64(st.Stat.UsedSpace), int64(st.Stat.UsedInodes), int64(len(st.Sessions))}
	points := [][4]int64{point}
	for _, p := range s.samples[name] {
		if p[0] < point[0] && p[0] >= stamp.Add(-7*24*time.Hour).Unix() {
			points = append(points, p)
			if len(points) == 96 {
				break
			}
		}
	}
	if s.samples == nil {
		s.samples = make(map[string][][4]int64)
	}
	s.samples[name] = points
}
func (s *server) pollVolumes() {
	vs := s.listVolumes()
	for _, v := range vs {
		if s.ctx.Err() != nil {
			return
		}
		p, e := s.lookup(v.Name)
		if e != nil {
			continue
		}
		ctx, cancel := context.WithTimeout(s.ctx, 20*time.Second)
		b, e := s.runtime.SDK(ctx, p, jfsclient.Request{Operation: "status"})
		cancel()
		if e == nil {
			s.sample(p, b)
		}
	}
}

func (s *server) monitor() {
	t := time.NewTicker(5 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-t.C:
			s.pollVolumes()
		}
	}
}
