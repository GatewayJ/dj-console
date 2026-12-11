package storageiam

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestMountAssumeRoleUsesVolumePrefix(t *testing.T) {
	for _, tc := range []struct{ volume, session string }{
		{"volume", "djfs-volume"},
		{strings.Repeat("v", 59), "djfs-" + strings.Repeat("v", 59)},
		{strings.Repeat("v", 60), strings.Repeat("v", 60)},
		{strings.Repeat("v", 63), strings.Repeat("v", 63)},
	} {
		t.Run(tc.volume, func(t *testing.T) {
			issuer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if err := r.ParseForm(); err != nil {
					t.Error(err)
				}
				if r.Form.Get("Action") != "AssumeRole" || r.Form.Get("RoleArn") != "arn:aws-cn:iam::123456789012:role/djfs" || r.Form.Get("RoleSessionName") != tc.session || !strings.Contains(r.Header.Get("Authorization"), "/cn-north-1/sts/aws4_request") {
					t.Error("incorrect AssumeRole request")
				}
				var p policy
				if err := json.Unmarshal([]byte(r.Form.Get("Policy")), &p); err != nil {
					t.Error(err)
					return
				}
				if len(p.Statement) != 3 {
					t.Error("missing policy statements")
					return
				}
				if got := p.Statement[2].Resource[0]; got != "arn:aws-cn:s3:::shared/"+tc.volume+"/*" {
					t.Errorf("unexpected object resource %q", got)
				}
				if !slices.Contains(p.Statement[2].Action, "s3:PutObjectTagging") || !slices.Contains(p.Statement[2].Action, "s3:RestoreObject") {
					t.Error("missing S3 tier operations")
				}
				io.WriteString(w, `<AssumeRoleResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><AssumeRoleResult><Credentials><AccessKeyId>temporary</AccessKeyId><SecretAccessKey>temporary-secret</SecretAccessKey><SessionToken>temporary-token</SessionToken><Expiration>2099-01-01T00:00:00Z</Expiration></Credentials></AssumeRoleResult></AssumeRoleResponse>`)
			}))
			defer issuer.Close()
			cfg := STSConfig{Endpoint: issuer.URL, Region: "cn-north-1", RoleARN: "arn:aws-cn:iam::123456789012:role/djfs"}
			c, err := MountCredentials(t.Context(), "http://unused.invalid", Account{"test-key", "test-secret"}, cfg, "shared", tc.volume, ReadWrite)
			if err != nil || c.AccessKeyID != "temporary" || c.SessionToken != "temporary-token" {
				t.Fatalf("STS failed: %v", err)
			}
		})
	}
}

func TestMountSTSEndpoint(t *testing.T) {
	for _, tc := range []struct{ source, override, role, want, region string }{
		{"http://minio.test:9000", "", "", "http://minio.test:9000", "us-east-1"},
		{"https://s3.amazonaws.com", "", "arn:aws:iam::123456789012:role/djfs", "https://sts.us-east-1.amazonaws.com", "us-east-1"},
		{"https://s3.cn-north-1.amazonaws.com.cn", "", "arn:aws-cn:iam::123456789012:role/djfs", "https://sts.cn-north-1.amazonaws.com.cn", "cn-north-1"},
		{"https://s3.amazonaws.com", "https://sts.eu-west-2.amazonaws.com", "configured", "https://sts.eu-west-2.amazonaws.com", "eu-west-2"},
		{"https://s3.eu-west-1.amazonaws.com", "https://custom.test", "configured", "https://custom.test", "eu-west-1"},
	} {
		c, err := (STSConfig{Endpoint: tc.override, RoleARN: tc.role}).resolve(t.Context(), tc.source)
		if err != nil || c.Endpoint != tc.want || c.Region != tc.region {
			t.Errorf("%s: got %s %s, err %v", tc.source, c.Endpoint, c.Region, err)
		}
	}
	if _, err := (STSConfig{}).resolve(t.Context(), "https://s3.eu-west-1.amazonaws.com"); err == nil {
		t.Error("accepted AWS AssumeRole without a role ARN")
	}
}
