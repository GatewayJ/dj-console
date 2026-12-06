package console

import (
	"crypto/rand"
	"errors"
	"net/url"

	"juicefs-console/internal/filesystem"
	"juicefs-console/internal/postgres/pgschema"
	"juicefs-console/internal/rustfsiam"
)

type externalInput struct {
	Name, Tenant, MetaURL, Password, Endpoint, Bucket, AccessKey, SecretKey string
	Mode, AccountMode, PasswordTicket, MountAccess                          string
	DirectoryQuota                                                          bool
}

func (s *server) prepareConnection(in externalInput) (filesystem.Profile, *url.URL, error) {
	if in.AccountMode != "" && in.AccountMode != "shared" && in.AccountMode != "independent" {
		return filesystem.Profile{}, nil, errors.New("账号模式无效")
	}
	independent := in.Mode == "format"
	if !independent && (in.MountAccess != "" || in.DirectoryQuota) {
		return filesystem.Profile{}, nil, errors.New("挂载权限只能在创建文件系统时设置")
	}
	if independent && in.AccountMode == "shared" {
		return filesystem.Profile{}, nil, errors.New("设置挂载权限需要使用独立账号")
	}
	if independent {
		if in.MountAccess == "" {
			in.MountAccess = filesystem.MountReadWrite
		}
		if in.MountAccess != filesystem.MountReadWrite && in.MountAccess != filesystem.MountReadOnly {
			return filesystem.Profile{}, nil, errors.New("请选择有效的文件访问权限")
		}
		if !s.createDefaults.OffersIndependentAccounts() {
			return filesystem.Profile{}, nil, errors.New("部署未配置独立账号签发权限")
		}
		// Privileged provisioning always uses deployment-owned endpoints.
		in.MetaURL = s.createDefaults.MetaURL
		in.Password = ""
	}
	if in.Mode == "format" && in.Tenant == "" {
		in.Tenant = in.Name
	}
	base, err := url.Parse(in.MetaURL)
	if err != nil {
		return filesystem.Profile{}, nil, errors.New("元数据地址无效")
	}
	if pw, ok := base.User.Password(); ok {
		in.Password = pw
		base.User = url.User(base.User.Username())
		in.MetaURL = base.String()
	}
	p := filesystem.Profile{Name: in.Name, Tenant: in.Tenant, MetaURL: in.MetaURL, Bucket: in.Bucket, MountAccess: in.MountAccess, DirectoryQuota: in.DirectoryQuota}
	if in.Mode == "update" && p.Bucket != "" {
		p.Storage = "s3"
		if in.AccessKey == "" || in.SecretKey == "" {
			return filesystem.Profile{}, nil, errors.New("请重新输入桶凭证")
		}
	}
	switch in.Mode {
	case "update":
	case "format":
		if base.Scheme != "postgres" {
			return filesystem.Profile{}, nil, errors.New("独立挂载账号需要 PostgreSQL")
		}
		if in.Bucket != "" || in.AccessKey != "" || in.SecretKey != "" {
			return filesystem.Profile{}, nil, errors.New("请选择已配置的对象存储")
		}
		if in.Endpoint == "" && len(s.createDefaults.Endpoints) == 1 {
			in.Endpoint = s.createDefaults.Endpoints[0].Endpoint
		}
		selected, e := s.createDefaults.EndpointFor(in.Endpoint)
		if e != nil {
			return filesystem.Profile{}, nil, e
		}
		p.Bucket, err = rustfsiam.BucketURL(selected.Endpoint, p.Name)
		if err != nil {
			return filesystem.Profile{}, nil, err
		}
		p.ScopedS3, p.Independent, p.Storage = true, true, "s3"
		p.SchemaClaim, p.BucketClaim = rand.Text(), rand.Text()
		in.AccessKey = "JFS" + p.BucketClaim[:17]
		in.SecretKey = rand.Text() + rand.Text()
		p.MetaURL, err = pgschema.Address(in.MetaURL, p.Name)
		if err != nil {
			return filesystem.Profile{}, nil, err
		}
		u, _ := url.Parse(p.MetaURL)
		u.User = url.User(pgschema.RoleName(p.SchemaClaim))
		p.MetaURL = u.String()
		in.Password, err = s.passwordForCreate(p.Name, in.PasswordTicket)
		if err != nil {
			return filesystem.Profile{}, nil, err
		}
	case "attach":
		if in.Bucket != "" || in.AccessKey != "" || in.SecretKey != "" {
			return filesystem.Profile{}, nil, errors.New("接入已有卷时只需要元数据连接")
		}
	default:
		return filesystem.Profile{}, nil, errors.New("请选择接入方式")
	}
	uri, err := filesystem.Validate(p)
	if err != nil {
		return filesystem.Profile{}, nil, err
	}
	if in.Password != "" && uri.User == nil {
		return filesystem.Profile{}, nil, errors.New("使用数据库密码时请在 META-URL 中填写用户名")
	}
	p.Auth = filesystem.Credentials{Password: in.Password, AccessKey: in.AccessKey, SecretKey: in.SecretKey}
	if p.MountAccess == filesystem.MountReadOnly {
		p.Auth.WriterSecret = rand.Text() + rand.Text()
	}
	return p, uri, nil
}
