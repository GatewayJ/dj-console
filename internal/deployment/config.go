package deployment

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"juicefs-console/internal/filesystem"
	"juicefs-console/internal/postgres/statestore"
)

type Config struct {
	Admin struct {
		Username string `json:"username"`
		Password string `json:"password"`
	} `json:"admin"`
	Postgres            *deploymentPostgres  `json:"postgres"`
	Volumes             []filesystem.Profile `json:"volumes"`
	StateStore          statestore.Config    `json:"-"`
	ObjectStorage       []StorageEndpoint    `json:"object_storage,omitempty"`
	IndependentAccounts *bool                `json:"independent_accounts,omitempty"`
	CreateDefaults      *Defaults            `json:"-"`
}

type databaseLogin struct {
	Database string `json:"database"`
	Username string `json:"username"`
	Password string `json:"password"`
}
type deploymentPostgres struct {
	Endpoint       string          `json:"endpoint"`
	ClientEndpoint string          `json:"client_endpoint,omitempty"`
	Console        consoleDatabase `json:"console"`
	Metadata       *databaseLogin  `json:"metadata"`
}

type consoleDatabase struct {
	databaseLogin
	Schema  string `json:"schema"`
	Table   string `json:"table"`
	KeyFile string `json:"key_file"`
}

func (d databaseLogin) address(base url.URL, section string) (string, error) {
	if strings.TrimSpace(d.Username) == "" || strings.TrimSpace(d.Database) == "" || strings.Contains(d.Database, "/") || d.Password == "" {
		return "", fmt.Errorf("请填写 postgres.%s 的 database、username 和 password", section)
	}
	base.User = url.User(d.Username)
	base.Path = "/" + d.Database
	return base.String(), nil
}

// Resolve both database connections before applying the existing binding checks.
func (p deploymentPostgres) resolve(cfg *Config) error {
	base, err := postgresEndpoint(p.Endpoint)
	if err != nil {
		return err
	}
	addr, err := p.Console.address(*base, "console")
	if err != nil {
		return err
	}
	cfg.StateStore = statestore.Config{URL: addr, Password: p.Console.Password, Schema: p.Console.Schema, Table: p.Console.Table, KeyFile: p.Console.KeyFile}
	if p.ClientEndpoint != "" {
		if _, err := postgresEndpoint(p.ClientEndpoint); err != nil {
			return fmt.Errorf("postgres.client_endpoint: %w", err)
		}
	}
	if p.Metadata == nil {
		if cfg.IndependentAccounts != nil || p.ClientEndpoint != "" {
			return errors.New("配置 PostgreSQL 建卷选项需要提供 postgres.metadata")
		}
		if len(cfg.ObjectStorage) > 0 {
			// Existing volumes carry their own PostgreSQL connection. Their S3
			// issuer can be configured without granting volume creation access.
			cfg.CreateDefaults = &Defaults{Endpoints: cfg.ObjectStorage}
		}
		return nil
	}
	meta, err := p.Metadata.address(*base, "metadata")
	if err != nil {
		return err
	}
	cfg.CreateDefaults = &Defaults{MetaURL: meta, MetaPassword: p.Metadata.Password, ClientMetaEndpoint: p.ClientEndpoint, IndependentAccounts: cfg.IndependentAccounts, Endpoints: cfg.ObjectStorage}
	return nil
}

func postgresEndpoint(address string) (*url.URL, error) {
	base, err := url.Parse(address)
	if err != nil || base.Scheme != "postgres" || base.Hostname() == "" || base.User != nil || (base.Path != "" && base.Path != "/") || base.Fragment != "" {
		return nil, errors.New("PostgreSQL 服务地址只包含主机、端口和连接参数")
	}
	if _, err := filesystem.Validate(filesystem.Profile{Name: "default", Tenant: "default", MetaURL: base.String()}); err != nil {
		return nil, err
	}
	q, err := url.ParseQuery(base.RawQuery)
	if err != nil || q.Has("search_path") {
		return nil, errors.New("PostgreSQL 服务地址的连接参数无效，search_path 由卷配置提供")
	}
	return base, nil
}

func Parse(raw []byte) (Config, error) {
	var cfg Config
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(&cfg); err != nil {
		return cfg, fmt.Errorf("配置 JSON 无效：%w", err)
	}
	if d.Decode(&struct{}{}) != io.EOF {
		return cfg, errors.New("配置文件应包含一个 JSON 对象")
	}
	if cfg.Postgres == nil && (len(cfg.ObjectStorage) > 0 || cfg.IndependentAccounts != nil) {
		return cfg, errors.New("创建文件系统需要配置 postgres")
	}
	if cfg.Postgres != nil {
		if err := cfg.Postgres.resolve(&cfg); err != nil {
			return cfg, err
		}
	}
	return cfg, nil
}
func Revision(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// A web edit may reuse existing deployment bindings. Only a host-side edit can grant the
// process access to arbitrary files or repurpose non-S3 process secrets.
func (cfg Config) CheckBindings(trusted Config) error {
	if cfg.StateStore.KeyFile != trusted.StateStore.KeyFile ||
		cfg.StateStore.URL != trusted.StateStore.URL {
		return errors.New("请在服务器配置文件中更新管理凭证或状态库连接，然后从磁盘重新加载")
	}
	if c := cfg.CreateDefaults; c != nil {
		t := trusted.CreateDefaults
		if t == nil || c.MetaURL != t.MetaURL {
			return errors.New("请在服务器配置文件中设置新的元数据凭证绑定，然后从磁盘重新加载")
		}
		if t.OffersIndependentAccounts() && c.IndependentAccounts != nil && !*c.IndependentAccounts {
			return errors.New("停用独立 PostgreSQL 挂载账号签发需要修改服务器配置文件")
		}
	}
	for _, p := range cfg.Volumes {
		if !slices.ContainsFunc(trusted.Volumes, func(known filesystem.Profile) bool {
			known.Tenant = p.Tenant
			return known == p
		}) {
			return errors.New("请在服务器配置文件中登记新的静态卷连接，然后从磁盘重新加载")
		}
	}
	return nil
}

func Replace(path string, data []byte) error {
	target, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	info, err := os.Stat(target)
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(target), ".console-config-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Chmod(info.Mode().Perm() & 0600)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), target)
}
