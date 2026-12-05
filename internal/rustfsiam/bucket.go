package rustfsiam

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	smithyhttp "github.com/aws/smithy-go/transport/http"
)

// BucketURL accepts a path-style service address or a previously configured bucket URL.
func BucketURL(raw, volume string) (string, error) {
	u, e := url.Parse(raw)
	if e != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.Contains(strings.Trim(u.Path, "/"), "/") {
		return "", errors.New("请填写 S3 服务地址或单个桶的地址")
	}
	u.Path = "/jfs-" + volume
	u.RawPath = ""
	return u.String(), nil
}

func EnsureBucket(ctx context.Context, raw, claim, region string, admin Account) error {
	u, e := url.Parse(raw)
	if e != nil {
		return errors.New("桶地址无效")
	}
	bucket := strings.TrimPrefix(u.Path, "/")
	u.Path = ""
	if region == "" {
		region = "us-east-1"
	}
	client := s3.New(s3.Options{Region: region, BaseEndpoint: aws.String(u.String()), UsePathStyle: true, Credentials: credentials.NewStaticCredentialsProvider(admin.AccessKey, admin.SecretKey, ""), HTTPClient: &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}})
	key := aws.String(".juicefs-console/owner")
	matches := func() bool {
		r, e := client.GetObject(ctx, &s3.GetObjectInput{Bucket: &bucket, Key: key})
		if e != nil {
			return false
		}
		defer r.Body.Close()
		data, e := io.ReadAll(io.LimitReader(r.Body, 256))
		return e == nil && string(data) == claim
	}
	_, e = client.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: &bucket})
	if e == nil {
		if matches() {
			return nil
		}
		return errors.New("同名桶已存在且没有本次创建标识")
	}
	var resp *smithyhttp.ResponseError
	if !errors.As(e, &resp) || resp.HTTPStatusCode() != 404 {
		return errors.New("无法检查专属桶，请核对 S3 地址和管理权限")
	}
	input := &s3.CreateBucketInput{Bucket: &bucket}
	if region != "us-east-1" {
		input.CreateBucketConfiguration = &types.CreateBucketConfiguration{LocationConstraint: types.BucketLocationConstraint(region)}
	}
	if _, e = client.CreateBucket(ctx, input); e != nil {
		if matches() {
			return nil
		}
		return errors.New("创建专属桶失败")
	}
	_, e = client.PutObject(ctx, &s3.PutObjectInput{Bucket: &bucket, Key: key, Body: strings.NewReader(claim), IfNoneMatch: aws.String("*")})
	if e != nil && !matches() {
		return errors.New("无法登记专属桶的创建标识")
	}
	return nil
}
