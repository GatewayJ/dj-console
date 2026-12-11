package meta

import (
	"bytes"
	"net/http"
	"reflect"
	"testing"

	"github.com/vmihailenco/msgpack/v5"
)

func compactReadFixtures() (caller, requestLookup, responseLookup) {
	who := caller{UID: 1000, PID: 14925, GIDs: []uint32{1000}, OS: "linux", Check: true}
	req := requestLookup{ArgParent: 111, ArgName: "f000124", ArgInode: packPointer(new(Ino)), ArgAttr: packPointer(new(Attr)), ArgCheckPerm: true}
	ino := Ino(777)
	reply := responseLookup{ArgInode: packPointer(&ino), ArgAttr: packPointer(&Attr{
		Typ: TypeFile, Mode: 0644, Uid: 1000, Gid: 1000, Atime: 1700000031, Ctime: 1700000024, Mtime: 1700000000, Atimensec: 838384000, Ctimensec: 838384001, Mtimensec: 838384002, Nlink: 1, Length: 128, Full: true,
	})}
	return who, req, reply
}

func BenchmarkDJFSCompactClient(b *testing.B) {
	who, req, reply := compactReadFixtures()
	var buf rpcBody
	body := mountPayload{who: &who, arg: req}
	out := &readResponse{header: make(http.Header), compact: true}
	writeValue(out, &reply)
	if out.Len() == 0 {
		b.Fatal("no response")
	}
	b.ReportAllocs()
	for b.Loop() {
		buf.Reset()
		if err := body.encode(&buf, true); err != nil {
			b.Fatal(err)
		}
		var got responseLookup
		dec := acquireMountDecoder(bytes.NewReader(out.Bytes()))
		err := dec.Decode(&got)
		dec.release()
		if err != nil || got != reply {
			b.Fatalf("decode: %v, reply: %+v", err, got)
		}
	}
}

// Use the library's reflective implementation independently as the reference
// for both old map messages and format 2 arrays. In particular the anonymous
// RPCStatus fields are inlined and absent output pointers still carry a Value.
func checkCompactRead[Request, Reply any](t *testing.T, who caller, arg Request, reply Reply) {
	t.Helper()
	for _, compact := range []bool{false, true} {
		golden := func(values ...any) []byte {
			t.Helper()
			var buf bytes.Buffer
			enc := msgpack.NewEncoder(&buf)
			enc.UseCompactInts(true)
			enc.UseArrayEncodedStructs(compact)
			if err := enc.EncodeMulti(values...); err != nil {
				t.Fatal(err)
			}
			return buf.Bytes()
		}
		var request rpcBody
		payload := mountPayload{who: &who, arg: arg}
		if err := payload.encode(&request, compact); err != nil {
			t.Fatal(err)
		}
		want := golden(who, arg)
		if !bytes.Equal(request.Bytes(), want) {
			t.Fatalf("request %T compact=%v: got %x, want %x", arg, compact, request.Bytes(), want)
		}
		dec := msgpack.NewDecoder(bytes.NewReader(want))
		var gotWho caller
		var gotArg Request
		if err := decodeMountValue(dec, &gotWho); err != nil || !reflect.DeepEqual(who, gotWho) {
			t.Fatalf("caller compact=%v: %v got %+v, want %+v", compact, err, gotWho, who)
		}
		if err := decodeMountValue(dec, &gotArg); err != nil || !reflect.DeepEqual(arg, gotArg) {
			t.Fatalf("argument %T compact=%v: %v got %+v, want %+v", arg, compact, err, gotArg, arg)
		}
		out := &readResponse{header: make(http.Header), compact: compact}
		writeValue(out, &reply)
		want = golden(&reply)
		if !bytes.Equal(out.Bytes(), want) {
			t.Fatalf("reply %T compact=%v: got %x, want %x", reply, compact, out.Bytes(), want)
		}
		var got Reply
		reader := acquireMountDecoder(bytes.NewReader(want))
		err := reader.Decode(&got)
		reader.release()
		if err != nil || !reflect.DeepEqual(reply, got) {
			t.Fatalf("reply %T compact=%v: %v got %+v, want %+v", reply, compact, err, got, reply)
		}
	}
}

func TestDJFSCompactReadCompatibility(t *testing.T) {
	zero, max := uint32(0), ^uint32(0)
	attr := Attr{
		Flags: 255, Typ: TypeSymlink, Mode: 01777, Uid: max, Gid: 9, Rdev: 1 << 31,
		Atime: -1 << 63, Mtime: 1<<63 - 1, Ctime: -33,
		Atimensec: 111, Mtimensec: 999999999, Ctimensec: 333,
		Nlink: 5, Length: ^uint64(0), Parent: 1<<63 + 1, Full: true, KeepCache: true,
		AccessACL: 66, DefaultACL: 77, Tier: 88,
	}
	for _, who := range []caller{
		{}, {GIDs: []uint32{}, PrimaryGroup: &zero},
		{UID: max, PID: 72, GIDs: []uint32{7, 128, max}, PrimaryGroup: &max, Check: true, Behavior: "Hadoop", OS: "darwin"},
	} {
		for _, present := range []bool{false, true} {
			ino := rpcPointer[Ino]{Present: present, Value: ^Ino(0)}
			a := rpcPointer[Attr]{Present: present, Value: attr}
			st := RPCStatus{Failed: true, Code: "ENOENT"}
			checkCompactRead(t, who, requestLookup{1<<63 + 2, "name\xff", ino, a, true}, responseLookup{st, ino, a})
			checkCompactRead(t, who, requestGetAttr{1<<63 + 3, a}, responseGetAttr{st, a})
			checkCompactRead(t, who, requestGetAttr{}, responseGetAttr{})
		}
	}
}

func TestDJFSCompactReadRejectsTruncation(t *testing.T) {
	who, arg, _ := compactReadFixtures()
	var buf rpcBody
	if err := (mountPayload{who: &who, arg: arg}).encode(&buf, true); err != nil {
		t.Fatal(err)
	}
	for n := range buf.Len() {
		dec := msgpack.NewDecoder(bytes.NewReader(buf.Bytes()[:n]))
		if decodeMountValue(dec, &caller{}) == nil && decodeMountValue(dec, &requestLookup{}) == nil {
			t.Fatalf("accepted prefix of length %d/%d", n, buf.Len())
		}
	}
	// Missing a field must not turn a partial caller or attribute into a
	// valid operation. Exercise both fixed arrays and 16-bit array lengths.
	for _, data := range [][]byte{{0x91, 1}, {0xdc, 0, 1, 1}, {0x92, 1, 0x92, 0xc3, 0x91, 0}} {
		if decodeMountValue(msgpack.NewDecoder(bytes.NewReader(data)), &requestGetAttr{}) == nil {
			t.Fatalf("accepted wrong field count %x", data)
		}
	}
}
