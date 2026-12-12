package cmd

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/juicedata/juicefs/pkg/object"
	"github.com/urfave/cli/v2"
)

// Set by the release build. JuiceFS sessions use the upstream protocol version.
var djfsRelease = "dev"

// Administrative commands may change objects before their first metadata write.
// Check the transport before invoking any part of their native action.
func requireAdminMetadata(ctx *cli.Context) error {
	if strings.HasPrefix(ctx.Args().First(), "djfs://") {
		return fmt.Errorf("%s requires a native metadata connection; use the Console administrative interface", ctx.Command.Name)
	}
	return nil
}
func nativeAdmin(action cli.ActionFunc) cli.ActionFunc {
	return func(ctx *cli.Context) error {
		if err := requireAdminMetadata(ctx); err != nil {
			return err
		}
		return action(ctx)
	}
}

// Check the scoped list and object-read permissions with a single existing key.
// A new or empty volume can legitimately have no UUID marker or data objects.
func checkReadableBucket(store object.ObjectStorage, volume string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	objects, _, _, err := store.List(ctx, volume+"/", "", "", "", 1, false)
	if err != nil || len(objects) == 0 {
		return err
	}
	_, err = store.Head(ctx, objects[0].Key())
	return err
}
