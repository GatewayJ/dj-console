package console

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"slices"
	"time"

	"juicefs-console/internal/filesystem"
)

var errJobBusy = errors.New("该卷已有任务运行")

type job struct {
	TargetVolume                                   string `json:"TargetVolume,omitempty"`
	BackupStorage                                  string `json:"BackupStorage,omitempty"`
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
		return "", errJobBusy
	}
	if pending, ok := s.records.Destroys[name]; ok && (a.Op == "format" || a.Op == "destroy" && a.UUID != pending.UUID) {
		return "", errors.New("卷有待完成的销毁操作，请核对原 UUID")
	}
	j := s.newJob(name, a)
	if a.Op == "sync" && a.TargetVolume != "" && a.TargetVolume != name {
		if _, err := s.lookupLocked(a.TargetVolume); err != nil {
			return "", errors.New("目标卷不存在")
		}
		if s.busyLocked(a.TargetVolume) {
			return "", fmt.Errorf("目标卷 %s: %w", a.TargetVolume, errJobBusy)
		}
		j.TargetVolume = a.TargetVolume
	}
	s.jobList = append(s.jobList, j)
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
		if err == nil && j.Action == "backup" {
			if setting, readErr := s.readBackupSetting(j.ID); readErr == nil && setting.Name == j.Volume && setting.UUID != "" {
				j.BackupStorage = setting.Storage
			}
		}
		j.Detail = detail
		j.Finished = time.Now().Unix()
		s.mu.Lock()
		defer s.mu.Unlock()
		if j.State == "succeeded" && (j.Action == "format" || j.Action == "destroy") {
			saveCtx, stop := context.WithTimeout(context.Background(), 30*time.Second)
			err := s.finishRegistration(saveCtx, p, j.Action)
			stop()
			if err != nil {
				j.State = "failed"
				j.Detail = "卷操作已完成，但更新卷登记失败：" + err.Error()
			}
		}
		for i := len(s.jobList) - 1; i >= 0; i-- {
			if s.jobList[i].ID == j.ID {
				s.jobList[i] = j
				break
			}
		}
	}()
}
func (s *server) busyLocked(volume string) bool {
	return slices.ContainsFunc(s.jobList, func(j job) bool { return (j.Volume == volume || j.TargetVolume == volume) && j.State == "running" })
}
func (s *server) completedJobVolume(id, action string) string {
	j, ok := s.findJob(id)
	if ok && j.State == "succeeded" && j.Action == action {
		return j.Volume
	}
	return ""
}

func (s *server) findJob(id string) (job, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.jobList) - 1; i >= 0; i-- {
		if s.jobList[i].ID == id {
			return s.jobList[i], true
		}
	}
	return job{}, false
}
