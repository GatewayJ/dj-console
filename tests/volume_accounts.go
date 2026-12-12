//go:build ignore

// Print the number of service accounts in the lifecycle test's isolated MinIO instance.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/url"
	"os"
	"time"

	"github.com/minio/madmin-go/v3"
)

func main() {
	var cfg struct {
		Endpoint  string
		AccessKey string `json:"access_key"`
		SecretKey string `json:"secret_key"`
	}
	if err := json.NewDecoder(os.Stdin).Decode(&cfg); err != nil {
		log.Fatal(err)
	}
	endpoint, err := url.Parse(cfg.Endpoint)
	if err != nil {
		log.Fatal(err)
	}
	client, err := madmin.New(endpoint.Host, cfg.AccessKey, cfg.SecretKey, endpoint.Scheme == "https")
	if err != nil {
		log.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	list, err := client.ListServiceAccounts(ctx, cfg.AccessKey)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(len(list.Accounts))
}
