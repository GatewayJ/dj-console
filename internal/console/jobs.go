package console

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"time"

	"juicefs-console/internal/filesystem"
)

type job struct {
	TargetVolume                                   string `json:"TargetVolume,omitempty"`
	ID, Volume, Actor, Action, Path, State, Detail string
	Created, Finished                              int64
}

func (s *server) newJob(volume string, a action) job {
	return job{ID: rand.Text(), Volume: volume, Actor: s.admin, Action: a.Op, Path: a.Path, State: "running", Created: time.Now().Unix()}
}
func (s *server) start(name string, a action) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, e := s.lookupLocked(name)
	if e != nil {
		return "", e
	}
	if e = checkAction(a, p); e != nil {
		return "", e
	}
	if s.busyLocked(name) {
		return "", errors.New("该卷已有任务运行")
	}
	j := s.newJob(name, a)
	if a.Op == "sync" && a.TargetVolume != "" && a.TargetVolume != name {
		if _, err := s.lookupLocked(a.TargetVolume); err != nil {
			return "", errors.New("目标卷不存在")
		}
		if s.busyLocked(a.TargetVolume) {
			return "", errors.New("目标卷已有任务运行")
		}
		j.TargetVolume = a.TargetVolume
	}
	next := s.records
	next.Jobs = append(slices.Clip(next.Jobs), j)
	if e = s.saveLocked(next); e != nil {
		return "", e
	}
	s.runJob(p, j, a)
	return j.ID, nil
}
func (s *server) runJob(p filesystem.Profile, j job, a action) {
	s.workers.Add(1)
	go func() {
		defer s.workers.Done()
		ctx, cancel := context.WithTimeout(s.ctx, 2*time.Hour)
		defer cancel()
		detail, err := s.execute(ctx, p, j.ID, a)
		j.State = "succeeded"
		if err != nil {
			j.State = "failed"
			detail = err.Error()
		}
		j.Detail = detail
		j.Finished = time.Now().Unix()
		s.mu.Lock()
		defer s.mu.Unlock()
		next := s.records
		next.Jobs = slices.Clone(next.Jobs)
		for i := len(next.Jobs) - 1; i >= 0; i-- {
			if next.Jobs[i].ID == j.ID {
				next.Jobs[i] = j
				break
			}
		}
		if j.Action == "destroy" && j.State == "succeeded" {
			next.Connections = maps.Clone(next.Connections)
			delete(next.Connections, p.Name)
			if _, configured := s.profiles[p.Name]; configured {
				next.RetiredProfiles = maps.Clone(next.RetiredProfiles)
				if next.RetiredProfiles == nil {
					next.RetiredProfiles = make(map[string]string)
				}
				next.RetiredProfiles[p.Name] = profileEndpoint(p)
			}
		}
		if err = s.saveLocked(next); err != nil {
			fmt.Fprintln(os.Stderr, "无法写入任务结果", j.ID, err)
		}
	}()
}
func (s *server) busyLocked(volume string) bool {
	return slices.ContainsFunc(s.records.Jobs, func(j job) bool { return (j.Volume == volume || j.TargetVolume == volume) && j.State == "running" })
}
func (s *server) backupVolume(id string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, j := range s.records.Jobs {
		if j.ID == id && j.State == "succeeded" && j.Action == "backup" {
			return j.Volume
		}
	}
	return ""
}
