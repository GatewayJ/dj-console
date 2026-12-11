package meta

import (
	"errors"

	"github.com/vmihailenco/msgpack/v5"
	"github.com/vmihailenco/msgpack/v5/msgpcode"
)

// Named maps, nil and empty arrays retain the library's legacy struct rules,
// including when nested within a compact response or request.
func compactReadHeader[T any](d *msgpack.Decoder, v *T, fields int) (bool, error) {
	code, err := d.PeekCode()
	if err != nil {
		return false, err
	}
	if !msgpcode.IsFixedArray(code) && code != msgpcode.Array16 && code != msgpcode.Array32 {
		return false, d.Decode(v)
	}
	n, err := d.DecodeArrayLen()
	if err != nil {
		return false, err
	}
	if n == 0 {
		var zero T
		*v = zero
		return false, nil
	}
	if n != fields {
		return false, errors.New("msgpack: invalid field count for compact metadata")
	}
	return true, nil
}

// All fallback paths delegate to the pinned decoder. Only the four fixed
// operation types and the caller have generated array decoding routines.
func decodeMountValue(d *msgpack.Decoder, dst any) error {
	switch p := dst.(type) {
	case *caller:
		return decodeCompactCaller(d, p)
	case *requestGetAttr:
		return decodeCompactRequestGetAttr(d, p)
	case *requestLookup:
		return decodeCompactRequestLookup(d, p)
	case *responseGetAttr:
		return decodeCompactResponseGetAttr(d, p)
	case *responseLookup:
		return decodeCompactResponseLookup(d, p)
	default:
		return d.Decode(dst)
	}
}

func encodeReadResponse(e *msgpack.Encoder, v any, compact bool) error {
	if compact {
		switch p := v.(type) {
		case *responseGetAttr:
			return encodeCompactResponseGetAttr(e, p)
		case *responseLookup:
			return encodeCompactResponseLookup(e, p)
		}
	}
	return e.Encode(v)
}

func (d mountDecoder) Decode(dst any) error { return decodeMountValue(d.Decoder, dst) }

func (p mountPayload) encodeRead(e *msgpack.Encoder) error {
	if err := encodeCompactCaller(e, p.who); err != nil {
		return err
	}
	switch arg := p.arg.(type) {
	case requestGetAttr:
		return encodeCompactRequestGetAttr(e, &arg)
	case requestLookup:
		return encodeCompactRequestLookup(e, &arg)
	default:
		return e.Encode(p.arg)
	}
}
