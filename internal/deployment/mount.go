package deployment

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/minio/minio-go/v7/pkg/s3utils"
)

// MountStorage binds a volume's native object layout to a deployment-owned
// issuer. Buckets contains the concrete IAM resource for each object shard.
type MountStorage struct {
	Endpoint     string
	Region       string
	ClientBucket string
	Buckets      []string
}

func (s MountStorage) ShardBucket(q url.Values) (string, error) {
	index := 0
	if values, ok := q["shard"]; ok {
		if len(values) != 1 {
			return "", errors.New("expected one S3 shard index")
		}
		var err error
		index, err = strconv.Atoi(values[0])
		if err != nil || index < 0 || index >= len(s.Buckets) {
			return "", errors.New("invalid S3 shard index")
		}
	} else if len(s.Buckets) != 1 {
		return "", errors.New("missing S3 shard index")
	}
	return s.Buckets[index], nil
}

func SupportsMountStorage(kind string) bool {
	return strings.EqualFold(kind, "s3") || strings.EqualFold(kind, "minio")
}

func (d Defaults) MountStorage(kind, address string, shards int) (MountStorage, error) {
	var binding MountStorage
	kind = strings.ToLower(kind)
	if !SupportsMountStorage(kind) {
		return binding, errors.New("Token 挂载需要 S3 存储")
	}
	if shards < 0 || shards > 256 {
		return binding, errors.New("JuiceFS 分片数量需要在 0 至 256 之间")
	}

	// JuiceFS formats each shard address with fmt.Sprintf(template, index)
	// before parsing the URL (pkg/object/sharding.go). Parsing "%02d" as a
	// URL escape first would change the bucket name.
	seen := make(map[string]bool)
	for i := range max(1, shards) {
		concrete := address
		if shards > 1 {
			concrete = fmt.Sprintf(address, i)
		}
		endpoint, bucket, region, err := d.mountBucket(kind, concrete)
		if err != nil {
			return MountStorage{}, err
		}
		if i == 0 {
			binding.Endpoint, binding.Region = endpoint.Endpoint, region
			binding.ClientBucket = publicMountAddress(kind, address, shards, endpoint, bucket)
		} else if endpoint.Endpoint != binding.Endpoint || region != binding.Region {
			return MountStorage{}, errors.New("各个 S3 分片需要使用同一个存储服务和区域")
		}
		if seen[bucket] {
			return MountStorage{}, errors.New("S3 分片需要对应不同的存储桶")
		}
		seen[bucket] = true
		binding.Buckets = append(binding.Buckets, bucket)
	}
	return binding, nil
}

// Rewrite the native template only after its issuer and options are validated.
// Parsing a shard template as a URL would decode %02d in its bucket name.
func publicMountAddress(kind, address string, shards int, endpoint StorageEndpoint, bucket string) string {
	public := endpoint.ClientEndpoint
	if public == "" {
		if kind != "minio" {
			return address
		}
		public = endpoint.Endpoint
	}
	_, raw, _ := strings.Cut(withS3Scheme(kind, address), "://")
	hostPath, query, hasQuery := strings.Cut(raw, "?")
	if shards > 1 {
		host, path, _ := strings.Cut(strings.TrimRight(hostPath, "/"), "/")
		switch {
		case kind == "minio":
			bucket = minioBucket(path)
		case path != "":
			bucket, _, _ = strings.Cut(path, "/")
		default:
			bucket, _ = virtualS3Bucket(host)
		}
	}
	public += "/" + bucket
	if hasQuery {
		public += "?" + query
	}
	return public
}

func withS3Scheme(kind, raw string) string {
	if strings.Contains(raw, "://") {
		return raw
	}
	// Default schemes mirror JuiceFS v1.4.2 newS3 and newMinio.
	if kind == "minio" || (strings.Contains(raw, ".") && !strings.HasSuffix(raw, ".amazonaws.com")) {
		return "http://" + raw
	}
	return "https://" + raw
}

// The native MinIO driver consumes the first path component following its
// optional /minio/ prefix (pkg/object/minio.go).
func minioBucket(path string) string {
	bucket, _, _ := strings.Cut(strings.TrimPrefix(path, "minio/"), "/")
	return bucket
}

var regionName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9-]{0,62}$`)

func (d Defaults) mountBucket(kind, address string) (StorageEndpoint, string, string, error) {
	var none StorageEndpoint
	address = withS3Scheme(kind, address)
	if kind == "s3" {
		address = strings.TrimRight(address, "/")
	}
	u, err := url.Parse(address)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Fragment != "" {
		return none, "", "", errors.New("卷的 S3 地址无效")
	}
	query, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return none, "", "", errors.New("卷的 S3 地址参数无效")
	}
	// Only client-side S3 driver flags can be published in the mount format.
	// A signed URL or an arbitrary query value may contain credentials.
	for name, values := range query {
		switch name {
		case "region":
			if kind != "minio" || len(values) != 1 || !regionName.MatchString(values[0]) {
				return none, "", "", errors.New("卷的 MinIO 区域无效")
			}
		case "tls-insecure-skip-verify":
			if len(values) != 1 {
				return none, "", "", errors.New("S3 地址的布尔参数无效")
			}
			if _, err := strconv.ParseBool(values[0]); err != nil {
				return none, "", "", errors.New("S3 地址的布尔参数无效")
			}
		case "disable-checksum", "disable-100-continue":
			if len(values) != 1 || (!strings.EqualFold(values[0], "true") && !strings.EqualFold(values[0], "false")) {
				return none, "", "", errors.New("S3 地址的布尔参数无效")
			}
		default:
			return none, "", "", errors.New("卷的 S3 地址包含无法分发给客户端的参数")
		}
	}

	var origin, bucket string
	if strings.HasPrefix(u.Path, "//") {
		return none, "", "", errors.New("卷的 S3 存储桶路径无效")
	}
	if kind == "minio" {
		origin, bucket = u.Host, minioBucket(strings.TrimPrefix(u.Path, "/"))
	} else if path := strings.Trim(u.Path, "/"); path != "" {
		origin = u.Host
		bucket, _, _ = strings.Cut(path, "/")
	} else {
		bucket, origin = virtualS3Bucket(u.Host)
	}
	if s3utils.CheckValidBucketNameStrict(bucket) != nil {
		return none, "", "", errors.New("卷的 S3 存储桶名称无效")
	}
	if origin != "" {
		origin, err = canonicalEndpoint(u.Scheme + "://" + origin)
		if err != nil {
			return none, "", "", err
		}
	}
	ep, err := d.mountIssuer(origin)
	return ep, bucket, query.Get("region"), err
}

// The native S3 driver splits compatible virtual hosts at their first dot,
// accepts dotted bucket names on AWS, and resolves a bare bucket through AWS.
func virtualS3Bucket(host string) (bucket, origin string) {
	lower := strings.ToLower(host)
	split := strings.IndexByte(lower, '.')
	if (strings.HasSuffix(lower, ".amazonaws.com") || strings.HasSuffix(lower, ".amazonaws.com.cn")) && !strings.Contains(lower, ".vpce.") {
		split = strings.Index(lower, ".s3")
	}
	if split < 0 && strings.Contains(lower, ".") {
		return "", host
	}
	if split < 0 {
		return host, ""
	}
	return host[:split], host[split+1:]
}

func (d Defaults) mountIssuer(origin string) (StorageEndpoint, error) {
	var match StorageEndpoint
	for _, candidate := range d.Endpoints {
		if origin == "" {
			// A bare native S3 bucket has no issuer in its URL. It can use the
			// AWS region discovery path when exactly one AWS issuer is configured.
			u, err := url.Parse(candidate.Endpoint)
			if err != nil || !s3utils.IsAmazonEndpoint(*u) {
				continue
			}
		} else if origin != candidate.Endpoint && origin != candidate.ClientEndpoint {
			continue
		}
		if match.Endpoint != "" {
			return StorageEndpoint{}, errors.New("卷的 S3 地址对应多个已配置的存储服务，请指定唯一的服务地址")
		}
		match = candidate
	}
	if match.Endpoint == "" {
		return match, errors.New("卷的 S3 地址没有对应的已配置存储服务")
	}
	return match, nil
}
