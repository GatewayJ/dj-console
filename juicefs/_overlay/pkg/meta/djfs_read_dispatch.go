package meta

import (
	"bytes"

	"github.com/vmihailenco/msgpack/v5"
)

// One serve loop owns this codec. Caller identity and native arguments are
// decoded into fresh values on every request, including legacy map frames.
type readStreamCodec struct {
	readResponse
	input   bytes.Reader
	decoder msgpack.Decoder
}

// Avoid retaining a large frame or its decoder scratch through the idle TTL.
func (c *readStreamCodec) releaseInput() {
	c.input.Reset(nil)
	c.decoder = msgpack.Decoder{}
}
