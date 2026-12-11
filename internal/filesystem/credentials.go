package filesystem

import "os"

func (p Profile) MetadataPassword() string {
	return credential(p.Auth.Password, p.MetaPasswordEnv)
}

func (p Profile) ObjectCredentials() (accessKey, secretKey string) {
	return credential(p.Auth.AccessKey, p.AccessKeyEnv), credential(p.Auth.SecretKey, p.SecretKeyEnv)
}

func credential(value, variable string) string {
	if value != "" {
		return value
	}
	return os.Getenv(variable)
}
