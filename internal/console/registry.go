package console

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"juicefs-console/internal/filesystem"
)

type volume struct {
	Name, Tenant, Engine string
	Destroying           bool `json:"Destroying,omitempty"`
}
type savedConnection struct {
	Profile filesystem.Profile
	Secret  []byte
}
type records struct {
	RetiredProfiles map[string]string `json:",omitempty"`
	Connections     map[string]savedConnection
	Jobs            []job
}

func (s *server) loadRecords() error {
	err := s.store.ReadJSON("records.json", &s.records)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if s.records.Connections == nil {
		s.records.Connections = make(map[string]savedConnection)
	}
	s.cipher, err = s.credentialCipher()
	if err != nil {
		return err
	}
	seen := make(map[string]bool)
	for _, p := range s.profiles {
		u, _ := filesystem.Validate(p)
		seen[filesystem.EndpointID(u)] = true
	}
	for name, conn := range s.records.Connections {
		u, err := filesystem.Validate(conn.Profile)
		if err != nil || name != conn.Profile.Name || s.profiles[name].Name != "" || seen[filesystem.EndpointID(u)] {
			return fmt.Errorf("卷 %s 的连接配置无效或重复", name)
		}
		seen[filesystem.EndpointID(u)] = true
		if _, err = s.lookupLocked(name); err != nil {
			return err
		}
	}
	changed := false
	for name, endpoint := range s.records.RetiredProfiles {
		p, ok := s.profiles[name]
		if !ok || profileEndpoint(p) != endpoint {
			delete(s.records.RetiredProfiles, name)
			changed = true
		}
	}
	for i := range s.records.Jobs {
		j := &s.records.Jobs[i]
		if j.State == "running" {
			j.State = "interrupted"
			j.Detail = "服务已重启，请检查文件系统状态"
			j.Finished = time.Now().Unix()
			changed = true
		}
	}
	if changed {
		return s.saveLocked(s.records)
	}
	return nil
}

// The caller holds mu. Readers see the new catalog only after it has been saved.
func (s *server) saveLocked(next records) error {
	if err := s.store.WriteJSON("records.json", next); err != nil {
		return err
	}
	s.records = next
	return nil
}

// Existing catalog entries can reference the former shared META_PASSWORD binding.
// Only resolve that binding for the exact metadata database and login it belongs to.
func (s *server) resolveMetadataPassword(p filesystem.Profile) filesystem.Profile {
	if p.MetaPasswordEnv != "META_PASSWORD" || p.Auth.Password != "" || s.createDefaults.MetaPassword == "" {
		return p
	}
	target, err := url.Parse(p.MetaURL)
	base, e := url.Parse(s.createDefaults.MetaURL)
	if err == nil && e == nil && target.Scheme == base.Scheme && strings.EqualFold(target.Host, base.Host) && target.Path == base.Path && target.User.Username() == base.User.Username() {
		p.MetaPasswordEnv = ""
		p.Auth.Password = s.createDefaults.MetaPassword
	}
	return p
}

func profileEndpoint(p filesystem.Profile) string {
	u, _ := url.Parse(p.MetaURL) // Deployment profiles have already been validated.
	return filesystem.EndpointID(u)
}

func (s *server) lookupLocked(name string) (filesystem.Profile, error) {
	if p, ok := s.profiles[name]; ok {
		if s.records.RetiredProfiles[name] == profileEndpoint(p) {
			return filesystem.Profile{}, os.ErrNotExist
		}
		return p, nil
	}
	c, ok := s.records.Connections[name]
	if !ok {
		return filesystem.Profile{}, os.ErrNotExist
	}
	p := c.Profile
	b, err := s.cipher.Open(nil, nil, c.Secret, []byte(name))
	if err != nil {
		return p, errors.New("无法解密卷凭证")
	}
	err = json.Unmarshal(b, &p.Auth)
	return s.resolveMetadataPassword(p), err
}
func (s *server) lookup(name string) (filesystem.Profile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lookupLocked(name)
}
func (s *server) listVolumes() []volume {
	s.mu.Lock()
	defer s.mu.Unlock()
	profiles := maps.Clone(s.profiles)
	for name := range s.records.RetiredProfiles {
		delete(profiles, name)
	}
	for name, c := range s.records.Connections {
		profiles[name] = c.Profile
	}
	destroying := make(map[string]bool)
	for _, j := range s.records.Jobs {
		if j.Action == "destroy" && j.State == "running" {
			destroying[j.Volume] = true
		}
	}
	out := make([]volume, 0, len(profiles))
	for _, p := range profiles {
		engine, _, _ := strings.Cut(p.MetaURL, ":")
		out = append(out, volume{Name: p.Name, Tenant: p.Tenant, Engine: engine, Destroying: destroying[p.Name]})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Tenant != out[j].Tenant {
			return out[i].Tenant < out[j].Tenant
		}
		return out[i].Name < out[j].Name
	})
	return out
}
