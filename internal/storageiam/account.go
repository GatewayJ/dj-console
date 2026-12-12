// Package storageiam manages per-volume credentials using the MinIO admin SDK.
package storageiam

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/minio/madmin-go/v3"
	"github.com/minio/minio-go/v7/pkg/credentials"
	iampolicy "github.com/minio/pkg/v3/policy"
)

type Account struct{ AccessKey, SecretKey string }
type statement struct {
	Effect    string
	Action    []string
	Resource  []string
	Condition map[string]map[string][]string `json:",omitempty"`
}
type policy struct {
	Version   string
	Statement []statement
}

type Access int

const (
	ReadOnly Access = iota
	ReadWrite
	Format
)

func volumePolicy(volume string, access Access) policy {
	return bucketPolicy("arn:aws:s3:::"+volume, volume, access)
}
func bucketPolicy(arn, volume string, access Access, additionalObjectActions ...string) policy {
	bucketActions := []string{"s3:GetBucketLocation"}
	objectActions := []string{"s3:GetObject"}
	if access != ReadOnly {
		bucketActions = append(bucketActions, "s3:ListBucketMultipartUploads")
		objectActions = append(objectActions, "s3:PutObject", "s3:DeleteObject", "s3:AbortMultipartUpload", "s3:ListMultipartUploadParts")
	}
	objectActions = append(objectActions, additionalObjectActions...)
	if access == Format {
		bucketActions = append(bucketActions, "s3:CreateBucket")
	}
	return policy{"2012-10-17", []statement{
		{"Allow", bucketActions, []string{arn}, nil},
		{"Allow", []string{"s3:ListBucket"}, []string{arn}, map[string]map[string][]string{"StringLike": {"s3:prefix": {volume + "/*"}}}},
		{"Allow", objectActions, []string{arn + "/" + volume + "/*"}, nil},
	}}
}

type Issuer struct {
	client *madmin.AdminClient
	parent string
}

func New(endpoint string, admin Account) (*Issuer, error) {
	u, err := url.Parse(endpoint)
	if err != nil {
		return nil, err
	}
	client, err := madmin.NewWithOptions(u.Host, &madmin.Options{
		Secure: u.Scheme == "https",
		Creds:  credentials.NewStaticV4(admin.AccessKey, admin.SecretKey, ""),
	})
	if err != nil {
		return nil, err
	}
	return &Issuer{client, admin.AccessKey}, nil
}

func samePolicy(actual string, wanted []byte) bool {
	got, err := iampolicy.ParseConfig(strings.NewReader(actual))
	if err != nil {
		return false
	}
	expected, err := iampolicy.ParseConfig(bytes.NewReader(wanted))
	return err == nil && got.Equals(*expected)
}

// Ensure reuses the persisted key after a failed or interrupted format.
func (i *Issuer) Ensure(ctx context.Context, volume string, child Account, access Access) error {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	wanted, err := json.Marshal(volumePolicy(volume, access))
	if err != nil {
		return err
	}
	info, err := i.client.InfoServiceAccount(ctx, child.AccessKey)
	if err != nil {
		code := madmin.ToErrorResponse(err).Code
		if code != "XMinioInvalidIAMCredentials" && code != "NoSuchResource" {
			return fmt.Errorf("查询卷存储账号失败: %w", err)
		}
		_, err = i.client.AddServiceAccount(ctx, madmin.AddServiceAccountReq{
			AccessKey: child.AccessKey, SecretKey: child.SecretKey, Name: child.AccessKey, Policy: wanted,
		})
		if err != nil {
			return fmt.Errorf("创建卷存储账号失败: %w", err)
		}
		return i.verify(ctx, child.AccessKey, wanted)
	}
	if i.matches(info, child.AccessKey, wanted) {
		return nil
	}
	if access == ReadWrite {
		// A previous Console process may have stopped while format had CreateBucket.
		temporary, err := json.Marshal(volumePolicy(volume, Format))
		if err != nil {
			return err
		}
		if i.matches(info, child.AccessKey, temporary) {
			return nil
		}
	}
	return errors.New("已有存储账号的身份或策略与本卷不符")
}

func (i *Issuer) matches(info madmin.InfoServiceAccountResp, key string, wanted []byte) bool {
	return info.ParentUser == i.parent && info.Name == key && !info.ImpliedPolicy && samePolicy(info.Policy, wanted)
}

func (i *Issuer) verify(ctx context.Context, key string, wanted []byte) error {
	info, err := i.client.InfoServiceAccount(ctx, key)
	if err != nil {
		return fmt.Errorf("核对卷存储账号失败: %w", err)
	}
	if !i.matches(info, key, wanted) {
		return errors.New("卷存储账号或策略与配置不符")
	}
	return nil
}

func (i *Issuer) SetWritePolicy(ctx context.Context, volume, key string, access Access) error {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	wanted, err := json.Marshal(volumePolicy(volume, access))
	if err != nil {
		return err
	}
	if err = i.client.UpdateServiceAccount(ctx, key, madmin.UpdateServiceAccountReq{NewPolicy: wanted}); err != nil {
		return fmt.Errorf("更新卷存储权限失败: %w", err)
	}
	return i.verify(ctx, key, wanted)
}

// Remove only service accounts issued by this parent under the saved identifier.
func (i *Issuer) Remove(ctx context.Context, key string) error {
	if key == "" || key == i.parent {
		return errors.New("卷存储账号标识无效")
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	info, err := i.client.InfoServiceAccount(ctx, key)
	if err != nil {
		switch madmin.ToErrorResponse(err).Code {
		case "XMinioInvalidIAMCredentials", "NoSuchResource":
			return nil
		}
		return fmt.Errorf("查询卷存储账号失败: %w", err)
	}
	if info.Name != key || info.ParentUser != i.parent || info.ImpliedPolicy {
		return errors.New("存储账号归属与卷登记不符")
	}
	return i.client.DeleteServiceAccount(ctx, key)
}
