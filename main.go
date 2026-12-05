package main

import (
	"fmt"
	"log"
	"os"

	"juicefs-console/internal/console"
	"juicefs-console/internal/jfsclient"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "storage-worker" {
		if jfsclient.StorageWorker() != nil {
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "sdk-worker" {
		if e := jfsclient.SDKWorker(); e != nil {
			fmt.Fprintln(os.Stderr, "CONSOLE_ERROR", e)
			os.Exit(1)
		}
		return
	}
	if err := console.Serve(); err != nil {
		log.Fatal(err)
	}
}
