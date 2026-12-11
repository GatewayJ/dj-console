package storageiam

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"github.com/minio/minio-go/v7/pkg/s3utils"
)

type STSConfig struct {
	Endpoint string `json:"endpoint,omitempty"`
	Region   string `json:"region,omitempty"`
	RoleARN  string `json:"role_arn,omitempty"`
}
type MountSTS struct {
	AccessKeyID, SecretAccessKey, SessionToken string
	Expires                                    time.Time
}
type stsTransport struct{ ctx context.Context }

func (t stsTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return http.DefaultTransport.RoundTrip(r.WithContext(t.ctx))
}

func (c STSConfig) resolve(ctx context.Context, storage string) (STSConfig, error) {
	source, err := url.Parse(storage)
	if err != nil {
		return c, err
	}
	if c.Region == "" && c.Endpoint != "" {
		explicit, err := url.Parse(c.Endpoint)
		if err != nil {
			return c, err
		}
		// A regional AWS STS endpoint can serve a global or differently
		// located S3 endpoint. Its own region is used for request signing.
		labels := strings.Split(strings.ToLower(explicit.Hostname()), ".")
		if len(labels) >= 4 && (labels[0] == "sts" || labels[0] == "sts-fips") {
			switch strings.Join(labels[2:], ".") {
			case "amazonaws.com", "amazonaws.com.cn", "api.aws":
				c.Region = labels[1]
			}
		}
	}
	if c.Region == "" {
		c.Region = s3utils.GetRegionFromURL(*source)
		if c.Region == "" {
			c.Region = "us-east-1"
		}
	}
	if c.Endpoint == "" {
		c.Endpoint = storage
		if s3utils.IsAmazonEndpoint(*source) {
			if c.RoleARN == "" {
				return c, errors.New("AWS AssumeRole 需要配置 sts.role_arn")
			}
			ep, err := sts.NewDefaultEndpointResolverV2().ResolveEndpoint(ctx, sts.EndpointParameters{Region: &c.Region})
			if err != nil {
				return c, err
			}
			c.Endpoint = ep.URI.String()
		}
	}
	return c, nil
}

// Describe resolves only the issuer address and signing region. It never contacts
// the provider or returns the role ARN.
func (c STSConfig) Describe(storage string) (mode, endpoint, region string, err error) {
	mode = "storage"
	if c.Endpoint != "" {
		mode = "custom"
	} else if u, e := url.Parse(storage); e == nil && s3utils.IsAmazonEndpoint(*u) {
		mode = "aws"
	}
	resolved, err := c.resolve(context.Background(), storage)
	if err != nil {
		return mode, "", resolved.Region, err
	}
	return mode, resolved.Endpoint, resolved.Region, nil
}

func MountCredentials(ctx context.Context, endpoint string, issuer Account, config STSConfig, bucket, volume string, access Access) (MountSTS, error) {
	partition := "aws"
	if parts := strings.SplitN(config.RoleARN, ":", 3); len(parts) == 3 && parts[0] == "arn" && strings.HasPrefix(parts[1], "aws-") {
		partition = parts[1]
	}
	var objectActions []string
	if access == ReadWrite {
		// The native S3 driver attaches configured tier tags on PutObject
		// and calls RestoreObject when a file's archived chunks are restored.
		objectActions = []string{"s3:PutObjectTagging", "s3:RestoreObject"}
	}
	policy, err := json.Marshal(bucketPolicy("arn:"+partition+":s3:::"+bucket, volume, access, objectActions...))
	if err != nil {
		return MountSTS{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	config, err = config.resolve(ctx, endpoint)
	if err != nil {
		return MountSTS{}, err
	}
	opts := credentials.STSAssumeRoleOptions{
		AccessKey: issuer.AccessKey, SecretKey: issuer.SecretKey, Location: config.Region, Policy: string(policy), DurationSeconds: 3600,
	}
	if config.RoleARN != "" {
		opts.RoleARN = config.RoleARN
		opts.RoleSessionName = "djfs-" + volume
		if len(opts.RoleSessionName) > 64 {
			opts.RoleSessionName = volume
		}
	}
	provider := credentials.STSAssumeRole{
		STSEndpoint: config.Endpoint, Options: opts,
		Client: &http.Client{Transport: stsTransport{ctx}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}
	c, err := provider.Retrieve()
	if err != nil {
		return MountSTS{}, err
	}
	if c.AccessKeyID == "" || c.SecretAccessKey == "" || c.SessionToken == "" || !c.Expiration.After(time.Now()) {
		return MountSTS{}, errors.New("invalid S3 STS response")
	}
	return MountSTS{c.AccessKeyID, c.SecretAccessKey, c.SessionToken, c.Expiration}, nil
}
