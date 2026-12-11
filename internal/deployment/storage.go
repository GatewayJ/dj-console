package deployment

import (
	"errors"
	"fmt"
	"net/url"
	"strings"

	"juicefs-console/internal/filesystem"
	"juicefs-console/internal/storageiam"
)

type Defaults struct {
	IndependentAccounts *bool  `json:"independent_accounts,omitempty"`
	MetaURL             string `json:"meta_url"`
	MetaPassword        string
	ClientMetaEndpoint  string
	Endpoints           []StorageEndpoint `json:"endpoints"`
}

type StorageEndpoint struct {
	Name           string               `json:"name,omitempty"`
	Endpoint       string               `json:"endpoint"`
	ClientEndpoint string               `json:"client_endpoint,omitempty"`
	AccessKey      string               `json:"access_key"`
	SecretKey      string               `json:"secret_key"`
	STS            storageiam.STSConfig `json:"sts,omitzero"`
}

func (d Defaults) CanCreate() bool {
	return d.MetaURL != "" && len(d.Endpoints) > 0
}

func (d Defaults) OffersIndependentAccounts() bool {
	return d.CanCreate() && (d.IndependentAccounts == nil || *d.IndependentAccounts)
}

func (d *Defaults) Validate() error {
	if d.MetaURL != "" {
		p := filesystem.Profile{Name: "default", Tenant: "default", MetaURL: d.MetaURL}
		u, err := filesystem.Validate(p)
		if err != nil || u.Scheme != "postgres" {
			return errors.New("postgres.metadata 需要有效的 PostgreSQL 连接")
		}
	}
	if len(d.Endpoints) == 0 {
		return errors.New("请在 object_storage 配置至少一个对象存储")
	}
	seen := make(map[string]bool)
	for i := range d.Endpoints {
		e := &d.Endpoints[i]
		address, err := canonicalEndpoint(e.Endpoint)
		if err != nil {
			return fmt.Errorf("object_storage[%d].endpoint %w", i, err)
		}
		e.Endpoint = address
		if e.ClientEndpoint != "" {
			e.ClientEndpoint, err = canonicalEndpoint(e.ClientEndpoint)
			if err != nil {
				return fmt.Errorf("object_storage[%d].client_endpoint %w", i, err)
			}
		}
		if e.STS.Endpoint != "" {
			e.STS.Endpoint, err = canonicalEndpoint(e.STS.Endpoint)
			if err != nil {
				return fmt.Errorf("object_storage[%d].sts.endpoint %w", i, err)
			}
		}
		if seen[e.Endpoint] {
			return fmt.Errorf("object_storage[%d] 的地址重复", i)
		}
		seen[e.Endpoint] = true
		if strings.TrimSpace(e.AccessKey) == "" || strings.TrimSpace(e.SecretKey) == "" {
			return fmt.Errorf("object_storage[%d] 需要填写 access_key 和 secret_key", i)
		}
	}
	return nil
}

func canonicalEndpoint(address string) (string, error) {
	u, err := url.Parse(address)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || (u.EscapedPath() != "" && u.EscapedPath() != "/") || u.RawQuery != "" || u.ForceQuery || strings.Contains(address, "#") {
		return "", errors.New("需要填写 HTTP(S) 服务地址")
	}
	host := strings.ToLower(u.Host)
	if (u.Scheme == "https" && u.Port() == "443") || (u.Scheme == "http" && u.Port() == "80") {
		host = strings.TrimSuffix(host, ":"+u.Port())
	}
	return u.Scheme + "://" + host, nil
}

func (d Defaults) EndpointFor(address string) (StorageEndpoint, error) {
	address, err := canonicalEndpoint(address)
	if err != nil {
		return StorageEndpoint{}, err
	}
	for _, e := range d.Endpoints {
		if e.Endpoint == address {
			return e, nil
		}
	}
	return StorageEndpoint{}, errors.New("请选择部署配置中的对象存储")
}

func (e StorageEndpoint) Account() storageiam.Account {
	return storageiam.Account{AccessKey: e.AccessKey, SecretKey: e.SecretKey}
}

// ClientMetaURL applies the configured PostgreSQL address for direct mounts.
func (d Defaults) ClientMetaURL(meta url.URL) url.URL {
	base, _ := url.Parse(d.MetaURL)
	if d.ClientMetaEndpoint != "" && base != nil && meta.Scheme == base.Scheme && strings.EqualFold(meta.Host, base.Host) && meta.Path == base.Path {
		external, _ := url.Parse(d.ClientMetaEndpoint)
		meta.Host = external.Host
		q := meta.Query()
		for k, values := range external.Query() {
			q[k] = values
		}
		meta.RawQuery = q.Encode()
	}
	return meta
}
