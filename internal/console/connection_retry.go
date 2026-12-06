package console

import (
	"errors"
	"net/url"

	"juicefs-console/internal/filesystem"
	"juicefs-console/internal/postgres/pgschema"
)

func preserveConnection(p *filesystem.Profile, previous filesystem.Profile, uri *url.URL) error {
	if previous.Name == "" || previous.Tenant != p.Tenant {
		return errors.New("仅可修改网页登记的同一租户卷")
	}
	if previous.Independent || previous.ScopedS3 {
		return errors.New("独立卷的连接由 Console 管理")
	}
	p.LocalMount = previous.LocalMount
	if previous.BucketClaim != "" {
		if p.Bucket != previous.Bucket {
			return errors.New("请保留创建时分配的专属桶")
		}
		p.BucketClaim = previous.BucketClaim
	}
	if previous.SchemaClaim != "" {
		old, _ := url.Parse(previous.MetaURL)
		if filesystem.EndpointID(old) != filesystem.EndpointID(uri) {
			return errors.New("该卷使用创建时分配的 PostgreSQL schema，请保留对应的数据库和 schema")
		}
		p.SchemaClaim = previous.SchemaClaim
	}
	return nil
}

// Reuse the persisted resource claims and credentials when retrying a format job.
func (s *server) resumeFormatLocked(p *filesystem.Profile, previous filesystem.Profile, ticket string) (string, error) {
	if previous.MountAccess != p.MountAccess || previous.DirectoryQuota != p.DirectoryQuota {
		return "", errors.New("已登记卷的挂载权限与本次提交不同")
	}
	if previous.ScopedS3 != p.ScopedS3 {
		return "", errors.New("已登记的卷使用其他 S3 签发方式")
	}
	p.BucketClaim = previous.BucketClaim
	if p.ScopedS3 && !p.Independent {
		stored, e := s.lookupLocked(p.Name)
		if e != nil {
			return "", e
		}
		p.Auth.AccessKey, p.Auth.SecretKey = stored.Auth.AccessKey, stored.Auth.SecretKey
	}
	if previous.Independent != p.Independent {
		return "", errors.New("已登记的卷使用其他账号模式")
	}
	if p.Independent {
		saved, e := s.lookupLocked(p.Name)
		if e != nil {
			return "", e
		}
		u, _ := url.Parse(p.MetaURL)
		u.User = url.User(pgschema.RoleName(previous.SchemaClaim))
		p.MetaURL = u.String()
		if p.MetaURL != saved.MetaURL {
			return "", errors.New("现有卷的地址与部署配置不同")
		}
		if ticket != "" && p.Auth.Password != saved.Auth.Password {
			return "", errors.New("该卷已由另一份表单创建，请在连接指南查看挂载密码")
		}
		p.Auth = saved.Auth
	}
	if previous.MetaURL != p.MetaURL || previous.Bucket != p.Bucket || previous.Tenant != p.Tenant {
		return "", errors.New("同名卷已登记且创建参数不同")
	}
	p.SchemaClaim = previous.SchemaClaim
	for i := len(s.jobList) - 1; i >= 0; i-- {
		j := s.jobList[i]
		if j.Volume != p.Name {
			continue
		}
		if j.Action == "destroy" && j.State == "succeeded" {
			return "", errors.New("该卷已销毁，请使用新卷名")
		}
		if j.Action != "format" {
			continue
		}
		if j.State == "running" || j.State == "succeeded" {
			return j.ID, nil
		}
		break
	}
	// A completed registration remains idempotent after transient jobs are cleared.
	if s.records.Connections[p.Name].Initialized {
		j := s.newJob(p.Name, action{Op: "format"})
		j.State, j.Finished, j.Detail = "succeeded", j.Created, "卷已初始化"
		s.jobList = append(s.jobList, j)
		return j.ID, nil
	}
	return "", nil
}
