package meta

import (
	"bytes"
	"io"
	"reflect"
	"testing"

	"github.com/vmihailenco/msgpack/v5"
)

func TestDJFSMountCodecCompatibility(t *testing.T) {
	group := uint32(7)
	who := caller{UID: 123, PID: 0xffffffff, GIDs: []uint32{0, 128, 65536}, PrimaryGroup: &group, Check: true, OS: "linux"}
	req := requestLookup{
		ArgParent: 1<<63 + 17, ArgName: "first", ArgCheckPerm: true,
		ArgInode: packPointer(new(Ino)), ArgAttr: packPointer(&Attr{Uid: 1, Mtime: -42, Length: 1 << 56}),
	}
	first, err := encodeMountRequest(who, req)
	if err != nil {
		t.Fatal(err)
	}
	// A retry can still need the original bytes after another request has run.
	if _, err := encodeMountRequest(caller{}, true); err != nil {
		t.Fatal(err)
	}
	legacy := msgpack.NewDecoder(bytes.NewReader(first))
	var identity caller
	var lookup requestLookup
	if err := legacy.DecodeMulti(&identity, &lookup); err != nil || !reflect.DeepEqual(identity, who) || lookup != req {
		t.Fatalf("decode request: %v, caller=%+v lookup=%+v", err, identity, lookup)
	}

	// A truncated value and unread bytes must not carry over to another RPC.
	truncated := acquireMountDecoder(bytes.NewReader([]byte{0x92, 0x01, 0xca, 0x42}))
	_, err = truncated.DecodeRaw()
	truncated.release()
	if err == nil {
		t.Fatal("accepted truncated MessagePack")
	}
	reply := responseLookup{ArgInode: packPointer(&req.ArgParent), ArgAttr: req.ArgAttr}
	data, err := msgpack.Marshal(reply)
	if err != nil {
		t.Fatal(err)
	}
	decoder := acquireMountDecoder(bytes.NewReader(data))
	defer decoder.release()
	var got responseLookup
	if err := decoder.Decode(&got); err != nil || got != reply {
		t.Fatalf("decode reply: %v, got %+v", err, got)
	}
}

func BenchmarkDJFSLookupCodec(b *testing.B) {
	who := caller{UID: 1000, PID: 14925, GIDs: []uint32{1000}, OS: "linux"}
	req := requestLookup{ArgParent: 111, ArgName: "f000124", ArgInode: packPointer(new(Ino)), ArgAttr: packPointer(new(Attr))}
	ino := Ino(777)
	reply := responseLookup{ArgInode: packPointer(&ino), ArgAttr: packPointer(&Attr{
		Typ: TypeFile, Mode: 0644, Uid: 1000, Gid: 1000, Mtime: 1700000000, Nlink: 1, Length: 128, Full: true,
	})}
	data, err := msgpack.Marshal(reply)
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		body, err := encodeMountRequest(who, req)
		if err != nil || len(body) == 0 {
			b.Fatalf("encode lookup: %v", err)
		}
		var out responseLookup
		dec := acquireMountDecoder(io.NopCloser(bytes.NewReader(data)))
		err = dec.Decode(&out)
		dec.release()
		if err != nil || out != reply {
			b.Fatalf("decode lookup: %v, got %+v", err, out)
		}
	}
}

func TestDJFSReadPayloadCompatibility(t *testing.T) {
	group := uint32(0)
	who := caller{UID: 123, PID: 456, GIDs: []uint32{1, 7, 300}, PrimaryGroup: &group,
		Check: true, OS: "linux", Behavior: "Hadoop"}
	req := requestLookup{ArgParent: 1<<63 + 7, ArgName: "a\xff", ArgCheckPerm: true,
		ArgInode: packPointer(new(Ino)), ArgAttr: packPointer(&Attr{Gid: 400, Mtime: -42, Length: ^uint64(0)})}
	payload := mountPayload{who: &who, arg: req}
	var buf rpcBody
	if err := payload.encode(&buf, true); err != nil {
		t.Fatal(err)
	}
	size := buf.Len()
	var got caller
	var lookup requestLookup
	if err := msgpack.NewDecoder(&buf).DecodeMulti(&got, &lookup); err != nil || !reflect.DeepEqual(got, who) || lookup != req {
		t.Fatalf("compact lookup changed caller or arguments: %v %+v %+v", err, got, lookup)
	}
	buf.Reset()
	if err := payload.encode(&buf, false); err != nil {
		t.Fatal(err)
	}
	legacy, err := encodeMountRequest(who, req)
	if err != nil || !bytes.Equal(legacy, buf.Bytes()) || size >= len(legacy) {
		t.Fatalf("legacy fallback after compact request: %v, sizes %d / %d", err, size, len(legacy))
	}
	t.Logf("Lookup request: %d bytes, compact %d bytes", len(legacy), size)
}
