package console

import (
	"context"
	"errors"
	"net/url"
	"strings"

	"juicefs-console/internal/filesystem"
	"juicefs-console/internal/postgres"
	"juicefs-console/internal/postgres/pgschema"
	"juicefs-console/internal/storageiam"
)

func (s *server) formatVolume(ctx context.Context, p filesystem.Profile) error {
	owner, err := s.ownerProfile(p)
	if err != nil {
		return err
	}
	if p.SchemaClaim != "" {
		addr, pw := p.MetaURL, p.Auth.Password
		var role *pgschema.MountRole
		if p.Independent {
			def, e := pgschema.Address(s.createDefaults.MetaURL, p.Name)
			if e != nil {
				return e
			}
			u, _ := url.Parse(def)
			saved, _ := url.Parse(p.MetaURL)
			if filesystem.EndpointID(u) != filesystem.EndpointID(saved) {
				return errors.New("卷与签发服务配置不匹配")
			}
			service := s.stateConfig.Login()
			role = &pgschema.MountRole{Name: saved.User.Username(), Password: pw, Service: service, Managed: p.MountAccess != ""}
		}
		if err := pgschema.Ensure(ctx, addr, p.Name, pw, p.SchemaClaim, role); err != nil {
			return err
		}
	}
	if err := s.formatStorage(ctx, p, owner); err != nil {
		return err
	}
	if p.MountAccess != "" {
		return pgschema.GrantMountAccess(ctx, postgres.Login{URL: owner.MetaURL, Password: owner.Auth.Password}, p.Name, p.SchemaClaim, p.MountAccess == filesystem.MountReadWrite, p.DirectoryQuota)
	}
	return nil
}

func (s *server) formatStorage(ctx context.Context, p, owner filesystem.Profile) (err error) {
	if p.ScopedS3 {
		address, ok := strings.CutSuffix(p.Bucket, "/"+p.Name)
		selected, e := s.createDefaults.EndpointFor(address)
		if !ok || e != nil {
			return errors.New("该卷使用的对象存储 endpoint 未配置")
		}
		issuer, e := storageiam.New(selected.Endpoint, selected.Account())
		if e != nil {
			return e
		}
		if p.MountAccess == filesystem.MountReadOnly {
			reader := storageiam.Account{AccessKey: p.Auth.AccessKey, SecretKey: p.Auth.SecretKey}
			if e = issuer.Ensure(ctx, p.Name, reader, storageiam.ReadOnly); e != nil {
				return e
			}
		}
		writer := storageiam.Account{AccessKey: owner.Auth.AccessKey, SecretKey: owner.Auth.SecretKey}
		if e = issuer.Ensure(ctx, p.Name, writer, storageiam.ReadWrite); e != nil {
			return e
		}
		// Restore normal permissions even if format fails or its context is canceled.
		defer func() {
			err = errors.Join(err, issuer.SetWritePolicy(context.WithoutCancel(ctx), p.Name, writer.AccessKey, storageiam.ReadWrite))
		}()
		if e = issuer.SetWritePolicy(ctx, p.Name, writer.AccessKey, storageiam.Format); e != nil {
			return e
		}
	}
	args := []string{"format", "--no-update", "--storage", p.Storage, "--bucket", p.Bucket}
	args = append(args, p.FormatOptions.Args()...)
	_, err = s.runtime.Command(ctx, owner, "format", append(args, owner.MetaURL, p.Name)...)
	return err
}
