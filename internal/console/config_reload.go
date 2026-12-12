package console

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"time"

	"juicefs-console/internal/deployment"
	"juicefs-console/internal/postgres"
	"juicefs-console/internal/postgres/statestore"
)

var (
	errConfigBusy    = errors.New("有卷任务正在执行，请在完成后重新加载")
	errConfigChanged = errors.New("配置文件已变更，请重新读取")
	errConfigWrite   = errors.New("无法保存配置文件")
)

// The caller holds the configuration write lock until all resources are ready.
func (s *server) reloadDeployment(ctx context.Context, raw []byte, expectedRevision string, write bool) (bool, error) {
	cfg, err := deployment.Parse(raw)
	if err == nil && write {
		err = cfg.CheckBindings(s.trustedConfig)
	}
	if err != nil {
		return false, err
	}
	next := &server{}
	if err = next.configureDeployment(s.configPath, cfg); err != nil {
		return false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if slices.ContainsFunc(s.jobList, func(j job) bool { return j.State == "running" }) {
		return false, errConfigBusy
	}
	if next.createDefaults.MetaURL != "" && (next.createDefaults.MetaURL != s.createDefaults.MetaURL || next.createDefaults.MetaPassword != s.createDefaults.MetaPassword) {
		meta := postgres.Login{URL: next.createDefaults.MetaURL, Password: next.createDefaults.MetaPassword}
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if err := meta.Verify(ctx); err != nil {
			return false, errors.New("无法使用配置的账号和密码连接文件系统元数据库")
		}
	}
	old := s.store
	next.store = old
	oldConfig, newConfig := s.stateConfig, next.stateConfig
	oldConfig.KeyFile = newConfig.KeyFile
	oldConfig.Password = newConfig.Password
	if oldConfig == newConfig && s.stateConfig.Password != newConfig.Password {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if err := newConfig.Login().Verify(ctx); err != nil {
			return false, errors.New("无法使用新密码连接 Console 数据库")
		}
	}
	if oldConfig != newConfig {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		next.store, err = statestore.Open(ctx, newConfig)
		if err != nil {
			return false, fmt.Errorf("无法打开配置中的状态表：%v", err)
		}
		defer func() {
			if s.store != next.store {
				next.store.Close()
			}
		}()
	}
	if err = next.loadRecords(ctx); err != nil {
		return false, fmt.Errorf("无法用此配置读取卷登记：%v", err)
	}
	for _, name := range s.services.Volumes() {
		oldProfile, err := s.lookupLocked(name)
		newProfile, rebindErr := next.lookupLocked(name)
		if err != nil || rebindErr != nil || !oldProfile.Equal(newProfile) {
			return false, fmt.Errorf("请先停止卷 %s 的访问服务，再修改卷连接", name)
		}
	}
	// Check again after database validation in case a host operator edited the file.
	disk, err := os.ReadFile(s.configPath)
	if err != nil || (write && deployment.Revision(disk) != expectedRevision) || (!write && !bytes.Equal(disk, raw)) {
		return false, errConfigChanged
	}
	if write && !bytes.Equal(raw, disk) {
		if err = deployment.Replace(s.configPath, raw); err != nil {
			return false, fmt.Errorf("%w：%v", errConfigWrite, err)
		}
	}
	s.closeMountsIf(func(m *mountSession) bool {
		oldProfile, e1 := s.lookupLocked(m.setting.Name)
		newProfile, e2 := next.lookupLocked(m.setting.Name)
		if e1 != nil || e2 != nil || !oldProfile.Equal(newProfile) {
			return true
		}
		binding, e := next.createDefaults.MountStorage(m.setting.Storage, m.setting.Bucket, m.setting.Shards)
		if e != nil || !reflect.DeepEqual(binding, m.storage) {
			return true
		}
		token, e := next.mountToken(newProfile, m.setting.UUID)
		return e != nil || sha256.Sum256([]byte(token)) != m.token
	})
	reauth := s.admin != next.admin || s.passwordHash != next.passwordHash
	if reauth {
		s.sessions = next.sessions
	}
	s.admin, s.passwordHash = next.admin, next.passwordHash
	s.stateConfig, s.store, s.cipher = next.stateConfig, next.store, next.cipher
	s.createDefaults, s.profiles, s.records = next.createDefaults, next.profiles, next.records
	s.activeRevision = deployment.Revision(raw)
	if !write {
		s.trustedConfig = cfg
	}
	if old != s.store {
		s.jobList = nil
		s.samples = nil
		s.loadedBackups = nil
		old.Close()
	}
	return reauth, nil
}
