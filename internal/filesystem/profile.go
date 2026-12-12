package filesystem

import (
	"errors"
	"fmt"
	"net/url"
	"strings"

	"juicefs-console/internal/volumename"
)

const (
	MountReadOnly  = "read-only"
	MountReadWrite = "read-write"
)

type Profile struct {
	FormatOptions   FormatOptions `json:"format_options,omitzero"`
	MountAccess     string        `json:"mount_access,omitempty"`
	DirectoryQuota  bool          `json:"directory_quota,omitempty"`
	ScopedS3        bool          `json:"scoped_s3,omitempty"`
	Independent     bool          `json:"independent,omitempty"`
	SchemaClaim     string        `json:"schema_claim,omitempty"`
	LocalMount      string        `json:"local_mount,omitempty"`
	Auth            Credentials   `json:"-"`
	Name            string        `json:"name"`
	Tenant          string        `json:"tenant"`
	MetaURL         string        `json:"meta_url"`
	Storage         string        `json:"storage,omitempty"`
	Bucket          string        `json:"bucket,omitempty"`
	MetaPasswordEnv string        `json:"meta_password_env,omitempty"`
	AccessKeyEnv    string        `json:"access_key_env,omitempty"`
	SecretKeyEnv    string        `json:"secret_key_env,omitempty"`
}

// Equal compares persisted fields by value, including optional format settings.
func (p Profile) Equal(other Profile) bool {
	a, b := p.FormatOptions.TrashDays, other.FormatOptions.TrashDays
	p.FormatOptions.TrashDays, other.FormatOptions.TrashDays = nil, nil
	return p == other && (a == b || a != nil && b != nil && *a == *b)
}

type Credentials struct {
	Password, AccessKey, SecretKey string
	WriterSecret                   string `json:",omitempty"`
}

// SchemaEndpointID is also the persisted signing scope used for existing volume
// tokens. Volume name and filesystem UUID complete that scope.
func SchemaEndpointID(u *url.URL) string {
	return u.Scheme + "://" + strings.ToLower(u.Host) + u.EscapedPath() + "?" + u.Query().Get("search_path")
}

// EndpointID identifies one JuiceFS metadata namespace. PostgreSQL allows
// distinct native table prefixes in a single schema.
func EndpointID(u *url.URL) string {
	id := SchemaEndpointID(u)
	if prefix := u.Query().Get("table_prefix"); u.Scheme == "postgres" && prefix != "" {
		return "pg-table-prefix:" + url.QueryEscape(prefix) + ":" + id
	}
	return id
}

func Validate(p Profile) (*url.URL, error) {
	if p.MountAccess != "" && p.MountAccess != MountReadOnly && p.MountAccess != MountReadWrite {
		return nil, errors.New("mount_access 需要填写 read-only 或 read-write")
	}
	if !volumename.ValidExisting(p.Name) {
		return nil, errors.New("卷名无效，" + volumename.ExistingRule)
	}
	if !volumename.Valid(p.Tenant) {
		return nil, errors.New("所属租户无效，" + volumename.Rule)
	}
	u, err := url.Parse(p.MetaURL)
	if err != nil || u == nil || (u.Scheme != "postgres" && u.Scheme != "redis" && u.Scheme != "rediss") || u.Host == "" {
		return nil, errors.New("外部卷配置无效，请检查名称、租户与元数据地址")
	}
	if u.User != nil {
		if _, ok := u.User.Password(); ok {
			return nil, errors.New("请单独设置数据库密码，META-URL 中只填写用户名")
		}
	}
	for key := range u.Query() {
		if u.Scheme == "postgres" {
			switch strings.ToLower(key) {
			case "password", "sslpassword", "user", "host", "hostaddr", "port", "dbname", "service", "servicefile", "passfile":
				return nil, errors.New("请在 PostgreSQL 地址的账号、主机和数据库位置填写连接信息，密码使用密码输入框")
			}
			continue
		}
		switch key {
		case "sslmode", "search_path", "tls":
		default:
			return nil, fmt.Errorf("元数据连接不支持参数 %q", key)
		}
	}
	if p.Storage != "" && (p.Storage != "s3" || p.Bucket == "") {
		return nil, errors.New("新建外部卷需要 S3 存储和桶地址")
	}
	if p.Bucket != "" {
		b, err := url.Parse(p.Bucket)
		if err != nil || b.Host == "" || b.User != nil || b.RawQuery != "" || (b.Scheme != "https" && b.Scheme != "http") {
			return nil, errors.New("S3 桶地址无效")
		}
	}

	return u, nil
}
