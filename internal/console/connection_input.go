package console

import (
	"crypto/rand"
	"errors"
	"net/url"

	"juicefs-console/internal/filesystem"
	"juicefs-console/internal/postgres/pgschema"
	"juicefs-console/internal/rustfsiam"
)

type externalInput struct{ Name, Tenant, MetaURL, Password, Endpoint, Bucket, AccessKey, SecretKey, Mode, AccountMode, PasswordTicket string }

func (s *server) prepareConnection(in externalInput) (filesystem.Profile, *url.URL, error) {
	if in.AccountMode != "" && in.AccountMode != "shared" && in.AccountMode != "independent" {
		return filesystem.Profile{}, nil, errors.New("账号模式无效")
	}
	independent := in.Mode == "format" && in.AccountMode == "independent"
	if independent {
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
	p := filesystem.Profile{Name: in.Name, Tenant: in.Tenant, MetaURL: in.MetaURL, Bucket: in.Bucket}
	if in.Mode == "update" && p.Bucket != "" {
		p.Storage = "s3"
		if in.AccessKey == "" || in.SecretKey == "" {
			return filesystem.Profile{}, nil, errors.New("请重新输入桶凭证")
		}
	}
	switch in.Mode {
	case "update":
	case "format":
		if independent && base.Scheme != "postgres" {
			return filesystem.Profile{}, nil, errors.New("独立密码模式需要在部署配置中指定 PostgreSQL 地址")
		}
		storage := in.Bucket
		if len(s.createDefaults.Endpoints) != 0 || in.Endpoint != "" || independent {
			if in.Bucket != "" || in.AccessKey != "" || in.SecretKey != "" {
				return filesystem.Profile{}, nil, errors.New("已配置的对象存储使用服务端 AK/SK，请按 endpoint 选择")
			}
			if in.Endpoint == "" && len(s.createDefaults.Endpoints) == 1 {
				in.Endpoint = s.createDefaults.Endpoints[0].Endpoint
			}
			selected, err := s.createDefaults.EndpointFor(in.Endpoint)
			if err != nil {
				return filesystem.Profile{}, nil, err
			}
			storage = selected.Endpoint
			p.ScopedS3 = s.createDefaults.OffersIndependentAccounts()
			if !p.ScopedS3 {
				account := selected.Account()
				in.AccessKey, in.SecretKey = account.AccessKey, account.SecretKey
			}
		}
		p.Bucket, err = rustfsiam.BucketURL(storage, p.Name)
		if err != nil {
			return filesystem.Profile{}, nil, err
		}
		p.BucketClaim = rand.Text()
		if p.ScopedS3 {
			in.AccessKey = "JFS" + p.BucketClaim[:17]
			in.SecretKey = rand.Text() + rand.Text()
		}
		if base.Scheme == "postgres" {
			p.MetaURL, err = pgschema.Address(in.MetaURL, in.Name)
			if err != nil {
				return filesystem.Profile{}, nil, err
			}
			p.SchemaClaim = rand.Text()
			if independent {
				p.Independent = true
				u, _ := url.Parse(p.MetaURL)
				u.User = url.User(pgschema.RoleName(p.SchemaClaim))
				p.MetaURL = u.String()
				in.Password, err = s.passwordForCreate(p.Name, in.PasswordTicket)
				if err != nil {
					return filesystem.Profile{}, nil, err
				}
			}
		}
		p.Storage = "s3"
		if in.AccessKey == "" || in.SecretKey == "" {
			return filesystem.Profile{}, nil, errors.New("初始化 S3 卷需要该租户的访问凭证")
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
	return p, uri, nil
}
