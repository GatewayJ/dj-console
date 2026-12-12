package console

import (
	"crypto/rand"
	"errors"
	"net/url"

	"juicefs-console/internal/filesystem"
	"juicefs-console/internal/postgres/pgschema"
)

const (
	accountIndependent = "independent"
	accountShared      = "shared"
)

type externalInput struct {
	ClearPassword                                                           bool
	FormatOptions                                                           *filesystem.FormatOptions
	Name, Tenant, MetaURL, Password, Endpoint, Bucket, AccessKey, SecretKey string
	Mode, AccountMode, PasswordTicket, MountAccess                          string
	DirectoryQuota                                                          bool
}

func (s *server) prepareConnection(in externalInput) (filesystem.Profile, *url.URL, error) {
	if in.ClearPassword && in.Mode != "update" {
		return filesystem.Profile{}, nil, errors.New("仅更新连接时可以清除密码")
	}
	creating := in.Mode == "format"
	if in.AccountMode != "" && (!creating || (in.AccountMode != accountIndependent && in.AccountMode != accountShared)) {
		return filesystem.Profile{}, nil, errors.New("建卷账号模式无效")
	}
	independent := creating && in.AccountMode != accountShared
	if creating {
		if !s.createDefaults.CanCreate() {
			return filesystem.Profile{}, nil, errors.New("创建卷需要配置 postgres.metadata 和对象存储")
		}
		if in.Tenant == "" {
			in.Tenant = in.Name
		}
		// Provision only on the deployment's metadata database.
		in.MetaURL = s.createDefaults.MetaURL
		in.Password = s.createDefaults.MetaPassword
	}
	if independent {
		if !s.createDefaults.OffersIndependentAccounts() {
			return filesystem.Profile{}, nil, errors.New("部署未配置独立账号签发权限")
		}
		if in.MountAccess == "" {
			in.MountAccess = filesystem.MountReadWrite
		}
		if in.MountAccess != filesystem.MountReadWrite && in.MountAccess != filesystem.MountReadOnly {
			return filesystem.Profile{}, nil, errors.New("请选择有效的文件访问权限")
		}
	} else if in.MountAccess != "" || in.DirectoryQuota || in.PasswordTicket != "" {
		return filesystem.Profile{}, nil, errors.New("挂载权限和密码票据仅适用于独立账号")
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
	if opts := in.FormatOptions; opts != nil {
		if !creating {
			return filesystem.Profile{}, nil, errors.New("仅创建卷时可以指定 FormatOptions")
		}
		if err := opts.Validate(); err != nil {
			return filesystem.Profile{}, nil, err
		}
		p.FormatOptions = *opts
	}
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
			return filesystem.Profile{}, nil, errors.New("创建文件系统需要配置 PostgreSQL 元数据库")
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
		p.Bucket = selected.Endpoint + "/" + p.Name
		p.Storage = "s3"
		p.SchemaClaim = rand.Text()
		p.ScopedS3 = true
		in.AccessKey = "JFS" + rand.Text()[:17]
		in.SecretKey = rand.Text()
		p.MetaURL, err = pgschema.Address(in.MetaURL, p.Name)
		if err != nil {
			return filesystem.Profile{}, nil, err
		}
		p.Independent = independent
		if independent {
			u, _ := url.Parse(p.MetaURL)
			u.User = url.User(pgschema.RoleName(p.SchemaClaim))
			p.MetaURL = u.String()
			in.Password, err = s.passwordForCreate(p.Name, in.PasswordTicket)
			if err != nil {
				return filesystem.Profile{}, nil, err
			}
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
		p.Auth.WriterSecret = rand.Text()
	}
	return p, uri, nil
}
