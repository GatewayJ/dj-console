package console

import (
	"errors"
	"net/url"

	"juicefs-console/internal/filesystem"
	"juicefs-console/internal/postgres/pgschema"
)

// The catalog stores the client identity. Only internal operations on managed volumes
// receive the issuer account, using a deployment-owned address and transport settings.
func (s *server) ownerProfile(p filesystem.Profile) (filesystem.Profile, error) {
	if p.MountAccess == "" {
		return p, nil
	}
	return s.issuerProfile(p)
}

func (s *server) issuerProfile(p filesystem.Profile) (filesystem.Profile, error) {
	login := s.stateConfig.Login()
	base, err := url.Parse(login.URL)
	if err != nil {
		return p, err
	}
	expected, err := pgschema.Address(s.createDefaults.MetaURL, p.Name)
	if err != nil {
		return p, err
	}
	dest, _ := url.Parse(expected)
	client, err := url.Parse(p.MetaURL)
	if err != nil || !p.Independent || client.User.Username() != pgschema.RoleName(p.SchemaClaim) || filesystem.EndpointID(client) != filesystem.EndpointID(dest) || base.Host != dest.Host {
		return p, errors.New("卷与签发服务配置不匹配")
	}
	base.Path, base.RawPath = dest.Path, dest.RawPath
	addr, err := pgschema.Address(base.String(), p.Name)
	if err != nil {
		return p, err
	}
	p.MetaURL = addr
	p.Auth.Password = login.Password
	if p.MountAccess == filesystem.MountReadOnly {
		if len(p.SchemaClaim) < 17 || p.Auth.WriterSecret == "" {
			return p, errors.New("缺少服务器对象存储凭证")
		}
		p.Auth.AccessKey = "JFW" + p.SchemaClaim[:17]
		p.Auth.SecretKey = p.Auth.WriterSecret
	}
	return p, nil
}
