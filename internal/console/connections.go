package console

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"slices"
	"time"

	"juicefs-console/internal/filesystem"
	"juicefs-console/internal/jfsclient"
	"juicefs-console/internal/postgres/statestore"
)

func (s *server) connect(ctx context.Context, in externalInput) (string, error) {
	p, uri, err := s.prepareConnection(in)
	if err != nil {
		return "", err
	}
	var historyStart int
	if in.Mode == "attach" {
		s.mu.Lock()
		_, exists := s.records.Connections[p.Name]
		historyStart = len(s.jobList)
		s.mu.Unlock()
		if exists {
			return "", errors.New("卷名已存在")
		}
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		if _, err = s.runtime.SDK(ctx, p, jfsclient.Request{Operation: "status"}); err != nil {
			return "", err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.profiles[p.Name].Name != "" {
		return "", errors.New("该卷由部署配置管理")
	}
	// A concurrent destroy may have removed the registration after the SDK check.
	if in.Mode == "attach" && slices.ContainsFunc(s.jobList[historyStart:], func(j job) bool {
		return j.Volume == p.Name && j.Action == "destroy" && j.State == "succeeded"
	}) {
		return "", errors.New("验证连接期间该卷已销毁")
	}
	prev, exists := s.records.Connections[p.Name]
	if in.Mode == "update" {
		if !exists {
			return "", os.ErrNotExist
		}
		if slices.Contains(s.services.Volumes(), p.Name) {
			return "", errors.New("请先停止该卷的访问服务，再更新连接")
		}
		if err := preserveConnection(&p, prev.Profile, uri); err != nil {
			return "", err
		}
	} else if exists && in.Mode == "format" && prev.Profile.ScopedS3 {
		if id, err := s.resumeFormatLocked(&p, prev.Profile, in.PasswordTicket); err != nil || id != "" {
			return id, err
		}
	} else if exists {
		return "", errors.New("卷名已存在")
	}
	if s.busyLocked(p.Name) {
		return "", errors.New("卷正在执行任务")
	}
	endpoint := filesystem.EndpointID(uri)
	if s.recovering[endpoint] {
		return "", errors.New("元数据服务正在恢复")
	}
	for _, other := range s.profiles {
		u, _ := url.Parse(other.MetaURL)
		if filesystem.EndpointID(u) == endpoint {
			return "", errors.New("该元数据地址已由配置文件管理")
		}
	}
	for name, c := range s.records.Connections {
		u, _ := url.Parse(c.Profile.MetaURL)
		if name != p.Name && filesystem.EndpointID(u) == endpoint {
			return "", errors.New("元数据地址已登记")
		}
	}
	secret, err := json.Marshal(p.Auth)
	if err != nil {
		return "", err
	}
	connection := statestore.Connection{Profile: p, Secret: s.cipher.Seal(nil, nil, secret, []byte(p.Name))}
	if err = s.store.Register(ctx, connection); err != nil {
		return "", err
	}
	s.records.Connections[p.Name] = connection
	j := s.newJob(p.Name, action{Op: in.Mode})
	switch in.Mode {
	case "update":
		s.closeMountsIf(func(m *mountSession) bool { return m.setting.Name == p.Name })
		j.Action = "connection-update"
		j.Detail = "已更新卷连接"
	case "attach":
		j.Detail = "已验证卷连接"
	}
	if in.Mode != "format" {
		j.State = "succeeded"
		j.Finished = j.Created
	}
	s.jobList = append(s.jobList, j)
	if in.Mode == "format" {
		s.runJob(p, j, action{Op: "format"})
	}
	return j.ID, nil
}
