//go:build nos3

package object

import (
	"errors"

	"github.com/aws/aws-sdk-go-v2/aws"
)

// This build retains the native non-S3 drivers.
func NewS3WithProvider(string, string, aws.CredentialsProvider) (ObjectStorage, error) {
	return nil, errors.New("this JuiceFS binary was built without S3 support")
}
