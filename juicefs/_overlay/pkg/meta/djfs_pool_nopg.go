//go:build nopg

package meta

import (
	"context"
	"errors"
)

type mountPool struct{}

func newMountPool(int) *mountPool { return &mountPool{} }

func (*mountPool) newMeta(context.Context, string, *Config) (Meta, error) {
	return nil, errors.New("mount server requires PostgreSQL support")
}
