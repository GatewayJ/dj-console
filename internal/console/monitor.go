package console

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"time"

	"juicefs-console/internal/jfsclient"
)

func (s *server) sample(name string, b []byte) {
	var st struct {
		Stat     struct{ UsedSpace, UsedInodes uint64 }
		Sessions []json.RawMessage
	}
	if json.Unmarshal(b, &st) != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	points, err := s.history(name)
	stamp := time.Now().Truncate(time.Minute)
	if err == nil {
		point := [4]int64{stamp.Unix(), int64(st.Stat.UsedSpace), int64(st.Stat.UsedInodes), int64(len(st.Sessions))}
		out := [][4]int64{point}
		for _, p := range points {
			if p[0] < point[0] && p[0] >= stamp.Add(-7*24*time.Hour).Unix() {
				out = append(out, p)
			}
		}
		err = s.store.WriteJSON("history/"+name+".json", out)
	}
	if err != nil {
		log.Printf("卷 %s 无法保存监控记录: %v", name, err)
	}
}
func (s *server) history(name string) ([][4]int64, error) {
	out := [][4]int64{}
	err := s.store.ReadJSON("history/"+name+".json", &out)
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	return out, nil
}
func (s *server) monitor() {
	poll := func() {
		s.configGate.RLock()
		defer s.configGate.RUnlock()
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
				s.sample(p.Name, b)
			}
		}

	}
	t := time.NewTicker(5 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-t.C:
			poll()
		}
	}
}
