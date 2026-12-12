package console

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"sort"
	"strings"

	"juicefs-console/internal/filesystem"
)

type volume struct {
	Name, Tenant, Engine string
	Destroying           bool `json:"Destroying,omitempty"`
}

func (s *server) loadRecords(ctx context.Context) error {
	var err error
	s.records, err = s.store.Load(ctx)
	if err != nil {
		return err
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
	for name, endpoint := range s.records.RetiredProfiles {
		p, ok := s.profiles[name]
		if ok && profileEndpoint(p) == endpoint {
			continue
		}
		replacement := ""
		if ok && profileSchemaEndpoint(p) == endpoint {
			// Older catalogs identified a retired prefix by database and schema
			// only. Keep it retired when upgrading that same configured binding.
			replacement = profileEndpoint(p)
		}
		if err := s.store.Unregister(ctx, name, replacement); err != nil {
			return err
		}
		if replacement != "" {
			s.records.RetiredProfiles[name] = replacement
		} else {
			delete(s.records.RetiredProfiles, name)
		}
	}
	return nil
}

// The caller holds mu. Publish a completed format or destroy only after updating the catalog.
func (s *server) finishRegistration(ctx context.Context, p filesystem.Profile, action string) error {
	switch action {
	case "format":
		c, ok := s.records.Connections[p.Name]
		if !ok || c.Initialized {
			return nil
		}
		c.Initialized = true
		if err := s.store.Register(ctx, c); err != nil {
			return err
		}
		s.records.Connections[p.Name] = c
	case "destroy":
		retired := ""
		if _, configured := s.profiles[p.Name]; configured {
			retired = profileEndpoint(p)
		}
		if err := s.store.Unregister(ctx, p.Name, retired); err != nil {
			return err
		}
		s.closeMountsIf(func(m *mountSession) bool { return m.setting.Name == p.Name })
		delete(s.records.Destroys, p.Name)
		delete(s.records.Connections, p.Name)
		delete(s.samples, p.Name)
		if retired != "" {
			s.records.RetiredProfiles[p.Name] = retired
		}
	}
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

func profileSchemaEndpoint(p filesystem.Profile) string {
	u, _ := url.Parse(p.MetaURL)
	return filesystem.SchemaEndpointID(u)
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
	for _, j := range s.jobList {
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
