// Package rustfsiam provisions a volume-scoped RustFS service account.
package rustfsiam

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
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

func volumePolicy(bucket, volume string, readOnly bool) policy {
	arn := "arn:aws:s3:::" + bucket
	if readOnly {
		return policy{"2012-10-17", []statement{
			{"Allow", []string{"s3:GetBucketLocation"}, []string{arn}, nil},
			{"Allow", []string{"s3:ListBucket"}, []string{arn}, map[string]map[string][]string{"StringLike": {"s3:prefix": {volume + "/*"}}}},
			{"Allow", []string{"s3:GetObject"}, []string{arn + "/" + volume + "/*"}, nil},
		}}
	}
	return policy{"2012-10-17", []statement{
		{"Allow", []string{"s3:GetBucketLocation"}, []string{arn}, nil},
		{"Allow", []string{"s3:ListBucket", "s3:ListBucketMultipartUploads"}, []string{arn}, map[string]map[string][]string{"StringLike": {"s3:prefix": {volume + "/*"}}}},
		{"Allow", []string{"s3:GetObject", "s3:PutObject", "s3:DeleteObject", "s3:AbortMultipartUpload", "s3:ListMultipartUploadParts"}, []string{arn + "/" + volume + "/*"}, nil},
	}}
}

// IAM serializers may reorder lists or render a one-element array as a string.
func canonical(v any) any {
	switch a := v.(type) {
	case []any:
		result := make([]any, len(a))
		for i, x := range a {
			result[i] = canonical(x)
		}
		sort.Slice(result, func(i, j int) bool {
			left, _ := json.Marshal(result[i])
			right, _ := json.Marshal(result[j])
			return string(left) < string(right)
		})
		if len(result) == 1 {
			return result[0]
		}
		return result
	case map[string]any:
		for k, x := range a {
			a[k] = canonical(x)
		}
		return a
	}
	return v
}

func Ensure(ctx context.Context, bucketURL, volume, claim, region string, admin, child Account, readOnly bool) error {
	u, e := url.Parse(bucketURL)
	if e != nil {
		return errors.New("RustFS 桶地址无效")
	}
	bucket := strings.Trim(u.Path, "/")
	if bucket == "" || strings.ContainsAny(bucket, "/*?") {
		return errors.New("独立账号需要使用包含单个桶名的 RustFS 地址")
	}
	if region == "" {
		region = "us-east-1"
	}
	document := volumePolicy(bucket, volume, readOnly)
	marker := "juicefs-console:" + claim
	// RustFS display names start with a letter and are limited to 32 ASCII characters.
	label := "jfs-" + volume
	req := map[string]any{"accessKey": child.AccessKey, "secretKey": child.SecretKey, "policy": document, "name": label[:min(len(label), 32)], "description": marker}
	raw, _ := json.Marshal(req)
	request := func(method, path, query string, body []byte) (int, []byte, error) {
		endpoint := *u
		endpoint.Path = "/rustfs/admin/v3/" + path
		endpoint.RawPath = ""
		endpoint.RawQuery = query
		r, e := http.NewRequestWithContext(ctx, method, endpoint.String(), bytes.NewReader(body))
		if e != nil {
			return 0, nil, e
		}
		sum := sha256.Sum256(body)
		hash := hex.EncodeToString(sum[:])
		r.Header.Set("X-Amz-Content-Sha256", hash)
		if body != nil {
			r.Header.Set("Content-Type", "application/json")
		}
		e = v4.NewSigner().SignHTTP(ctx, aws.Credentials{AccessKeyID: admin.AccessKey, SecretAccessKey: admin.SecretKey}, r, hash, "s3", region, time.Now())
		if e != nil {
			return 0, nil, e
		}
		client := http.Client{Timeout: 25 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		res, e := client.Do(r)
		if e != nil {
			return 0, nil, errors.New("无法连接部署配置中的 RustFS 管理接口")
		}
		defer res.Body.Close()
		data, e := io.ReadAll(io.LimitReader(res.Body, 1<<20))
		return res.StatusCode, data, e
	}
	info := func() (bool, error) {
		status, data, e := request("GET", "info-service-account", "accessKey="+url.QueryEscape(child.AccessKey), nil)
		if e != nil {
			return false, e
		}
		if status == http.StatusNotFound {
			return false, nil
		}
		if status != http.StatusOK {
			return false, fmt.Errorf("无法检查 RustFS 账号（HTTP %d）", status)
		}
		var got struct {
			ParentUser, Description, Policy string
			ImpliedPolicy                   bool
		}
		var actual, wanted any
		expected, _ := json.Marshal(document)
		if json.Unmarshal(data, &got) != nil || got.ParentUser != admin.AccessKey || got.Description != marker || got.ImpliedPolicy || json.Unmarshal([]byte(got.Policy), &actual) != nil || json.Unmarshal(expected, &wanted) != nil || !reflect.DeepEqual(canonical(actual), canonical(wanted)) {
			return false, errors.New("已有 RustFS 账号的归属或策略与本卷不符")
		}
		return true, nil
	}
	if ok, e := info(); ok || e != nil {
		return e
	}
	status, _, e := request("PUT", "add-service-accounts", "", raw)
	if e != nil {
		return e
	}
	if ok, e := info(); ok || e != nil {
		return e
	}
	return fmt.Errorf("无法核对已签发的 RustFS 账号或策略（创建接口 HTTP %d）", status)
}
