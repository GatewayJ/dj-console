package console

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"juicefs-console/internal/deployment"
	"juicefs-console/internal/filesystem"
)

func (s *server) configure(filename string) error {
	raw, err := os.ReadFile(filename)
	if err != nil {
		return err
	}
	cfg, err := deployment.Parse(raw)
	if err != nil {
		return err
	}
	s.configPath = filename
	s.activeRevision = deployment.Revision(raw)
	s.trustedConfig = cfg
	return s.configureDeployment(filename, cfg)
}

func (s *server) configureDeployment(filename string, cfg deployment.Config) error {
	if strings.TrimSpace(cfg.Admin.Username) == "" || cfg.Admin.Password == "" {
		return errors.New("请配置 admin.username 和 admin.password")
	}
	s.stateConfig = cfg.StateStore
	if !filepath.IsAbs(s.stateConfig.KeyFile) && s.stateConfig.KeyFile != "" {
		s.stateConfig.KeyFile = filepath.Join(filepath.Dir(filename), s.stateConfig.KeyFile)
	}
	s.admin = cfg.Admin.Username
	s.passwordHash = sha256.Sum256([]byte(cfg.Admin.Password))
	s.sessions = make(map[[32]byte]time.Time)
	s.profiles = make(map[string]filesystem.Profile)
	seen := make(map[string]bool)
	if cfg.CreateDefaults != nil {
		defaults := *cfg.CreateDefaults
		defaults.Endpoints = slices.Clone(defaults.Endpoints)
		if err := defaults.Validate(); err != nil {
			return err
		}
		s.createDefaults = defaults
	}
	for _, p := range cfg.Volumes {
		p = s.resolveMetadataPassword(p)
		u, err := filesystem.Validate(p)
		if err != nil {
			return err
		}
		for _, key := range []string{p.MetaPasswordEnv, p.AccessKeyEnv, p.SecretKeyEnv} {
			if key != "" && os.Getenv(key) == "" {
				return fmt.Errorf("卷 %s 缺少环境变量 %s", p.Name, key)
			}
		}
		id := filesystem.EndpointID(u)
		if seen[id] || s.profiles[p.Name].Name != "" {
			return errors.New("多个卷使用相同名称或元数据地址")
		}
		seen[id] = true
		s.profiles[p.Name] = p
	}
	return nil
}
