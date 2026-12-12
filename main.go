package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"juicefs-console/internal/console"
	"juicefs-console/internal/deployment"
	"juicefs-console/internal/jfsclient"
)

func runMetadataServer(args []string) error {
	flags := flag.NewFlagSet("meta-server", flag.ContinueOnError)
	path := flags.String("mount-state-dir", "", "private directory shared with the Console")
	cli := flags.String("djfs", "", "paired djfs CLI path")
	flags.StringVar(cli, "juicefs", "", "alias for -djfs")
	limit := flags.Int("max-open-conns", jfsclient.DefaultPoolLimit, "maximum PostgreSQL connections per metadata pool")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *path == "" {
		return fmt.Errorf("meta-server requires -mount-state-dir")
	}
	dir, err := deployment.MountStateDir(*path, "")
	if err != nil {
		return err
	}
	bin, err := jfsclient.ResolveCLI(*cli)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return jfsclient.ServeMetadataServer(ctx, dir, bin, *limit)
}

func main() {
	if len(os.Args) > 1 && (os.Args[1] == "meta-server" || os.Args[1] == "mount-worker-launcher") {
		if err := runMetadataServer(os.Args[2:]); err != nil {
			log.Fatal(err)
		}
		return
	}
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
