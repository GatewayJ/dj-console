package console

import (
	"context"
	"errors"
	"net/url"
	"os"
	"strings"

	"juicefs-console/internal/filesystem"
	"juicefs-console/internal/postgres"
	"juicefs-console/internal/postgres/pgschema"
	"juicefs-console/internal/rustfsiam"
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
	if p.BucketClaim != "" {
		account := rustfsiam.Account{AccessKey: p.Auth.AccessKey, SecretKey: p.Auth.SecretKey}
		admin := account
		if p.ScopedS3 {
			// Use the stored bucket on retries, even if the endpoint list was reordered.
			address, ok := strings.CutSuffix(p.Bucket, "/jfs-"+p.Name)
			selected, err := s.createDefaults.EndpointFor(address)
			if !ok || err != nil {
				return errors.New("该卷使用的对象存储 endpoint 未配置")
			}
			admin = selected.Account()
		}
		if err := rustfsiam.EnsureBucket(ctx, p.Bucket, p.BucketClaim, os.Getenv("AWS_REGION"), admin); err != nil {
			return err
		}
		if p.ScopedS3 {
			if err := rustfsiam.Ensure(ctx, p.Bucket, p.Name, p.BucketClaim, os.Getenv("AWS_REGION"), admin, account, p.MountAccess == filesystem.MountReadOnly); err != nil {
				return err
			}
			if p.MountAccess == filesystem.MountReadOnly {
				writer := rustfsiam.Account{AccessKey: owner.Auth.AccessKey, SecretKey: owner.Auth.SecretKey}
				if err := rustfsiam.Ensure(ctx, p.Bucket, p.Name, p.BucketClaim, os.Getenv("AWS_REGION"), admin, writer, false); err != nil {
					return err
				}
			}
		}
	}
	if _, e := s.runtime.Command(ctx, owner, "format", "format", "--no-update", "--storage", p.Storage, "--bucket", p.Bucket, owner.MetaURL, p.Name); e != nil {
		return e
	}
	if p.MountAccess != "" {
		return pgschema.GrantMountAccess(ctx, postgres.Login{URL: owner.MetaURL, Password: owner.Auth.Password}, p.Name, p.SchemaClaim, p.MountAccess == filesystem.MountReadWrite, p.DirectoryQuota)
	}
	return nil
}
