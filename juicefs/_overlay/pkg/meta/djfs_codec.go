package meta

import (
	"bufio"
	"io"
	"sync"

	"github.com/vmihailenco/msgpack/v5"
)

// The HTTP bodies do not implement io.ByteScanner. Give MessagePack a
// reusable buffered reader so it needn't allocate 4 KiB for every body.
var mountReaders = sync.Pool{New: func() any { return bufio.NewReader(nil) }}

type mountDecoder struct {
	*msgpack.Decoder
	reader *bufio.Reader
}

func decodeMountReply(r io.Reader, out any) error {
	if b, ok := r.(*readBody); ok && b.Len() <= len(b.small) {
		d := msgpack.GetDecoder()
		d.Reset(b)
		err := decodeMountValue(d, out)
		// Only keep scratch space from valid, bounded replies.
		if err == nil {
			msgpack.PutDecoder(d)
		}
		return err
	}
	dec := acquireMountDecoder(r)
	defer dec.release()
	return dec.Decode(out)
}

func acquireMountDecoder(r io.Reader) mountDecoder {
	if _, ok := r.(io.ByteScanner); ok {
		return mountDecoder{Decoder: msgpack.NewDecoder(r)}
	}
	reader := mountReaders.Get().(*bufio.Reader)
	reader.Reset(r)
	return mountDecoder{msgpack.NewDecoder(reader), reader}
}

func (d mountDecoder) release() {
	// Pool only the fixed-size reader. The decoder can retain scratch space
	// proportional to the largest value, including a malformed request.
	if d.reader != nil {
		d.reader.Reset(nil)
		mountReaders.Put(d.reader)
	}
}

func acquireMountEncoder(w io.Writer) *msgpack.Encoder {
	enc := msgpack.GetEncoder()
	enc.Reset(w)
	enc.UseCompactInts(true)
	return enc
}

// A stream chooses its encoding after the handshake. HTTP retries always
// use the original map representation, even after an interrupted stream.
type mountPayload struct {
	who *caller
	arg any
	raw []byte
}

func (p mountPayload) encode(buf *rpcBody, compact bool) error {
	if p.who == nil {
		_, err := buf.Write(p.raw)
		return err
	}
	enc := acquireMountEncoder(buf)
	enc.UseArrayEncodedStructs(compact)
	var err error
	if compact {
		err = p.encodeRead(enc)
	} else {
		err = enc.EncodeMulti(*p.who, p.arg)
	}
	msgpack.PutEncoder(enc)
	return err
}

func encodeMountRequest(who caller, arg any) ([]byte, error) {
	// The HTTP transport can still be reading the body after Do returns.
	// Keep ownership of its bytes with the request, including on retries.
	var buf rpcBody
	buf.Grow(512) // Fits a typical Lookup or GetAttr without growing the buffer.
	err := (mountPayload{who: &who, arg: arg}).encode(&buf, false)
	return buf.Bytes(), err
}
