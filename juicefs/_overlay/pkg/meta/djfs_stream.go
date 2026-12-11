package meta

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"syscall"

	"github.com/vmihailenco/msgpack/v5"
)

// Apply the same redaction to the format embedded in both native backup formats.
func (c *Config) redactMountBackup(f *Format) {
	if c.mountBackupBucket != "" {
		f.Bucket = c.mountBackupBucket
		f.AccessKey = ""
		f.RemoveSecret()
	}
}

type backupFrame struct {
	Data     []byte `msgpack:",omitempty"`
	Segment  string `msgpack:",omitempty"`
	Count    int    `msgpack:",omitempty"`
	Complete bool   `msgpack:",omitempty"`
}

type backupStream struct {
	encoder *msgpack.Encoder
}

func (s backupStream) Write(data []byte) (int, error) {
	// A native segment can be much larger than an individual network frame.
	written := 0
	for written < len(data) {
		n := min(len(data)-written, 128<<10)
		if err := s.encoder.Encode(backupFrame{Data: data[written : written+n]}); err != nil {
			return written, err
		}
		written += n
	}
	return written, nil
}

func (w *worker) serveBinaryDump(ctx Context, out http.ResponseWriter, r *http.Request) {
	var threads int
	if decode(r, &threads) != nil || threads < 1 || threads > 256 {
		http.Error(out, "invalid dump options", http.StatusBadRequest)
		return
	}
	out.Header().Set("Content-Type", "application/msgpack")
	stream := backupStream{msgpack.NewEncoder(out)}
	options := &DumpOption{Threads: threads, Progress: func(name string, count int) {
		if stream.encoder.Encode(backupFrame{Segment: name, Count: count}) != nil {
			ctx.Cancel()
		}
	}}
	if w.native.DumpMetaV2(ctx, stream, options) == nil {
		_ = stream.encoder.Encode(backupFrame{Complete: true})
	}
}

func (m *rpcMeta) DumpMetaV2(ctx Context, dst io.Writer, opt *DumpOption) error {
	opt = opt.check()
	if opt.KeepSecret {
		return syscall.EACCES
	}
	return m.readReply(ctx, "DumpMetaV2", opt.Threads, func(r io.Reader) error {
		decoder := msgpack.NewDecoder(r)
		for {
			var frame backupFrame
			if err := decoder.Decode(&frame); err != nil {
				return errors.Join(errors.New("incomplete binary metadata dump"), err)
			}
			switch {
			case frame.Complete:
				return nil
			case frame.Segment != "":
				if opt.Progress != nil {
					opt.Progress(frame.Segment, frame.Count)
				}
			default:
				n, err := dst.Write(frame.Data)
				if err != nil {
					return err
				}
				if n != len(frame.Data) {
					return io.ErrShortWrite
				}
			}
		}
	})
}

type changeRecord struct {
	Version int64
	Entry   string
}

// The PostgreSQL changelog stores the serialized Hadoop delegation credential
// as an argument to these two operations. Keep their place in the event stream.
func publicChange(entry string) string {
	stamp, body, ok := strings.Cut(entry, "|")
	if !ok {
		return entry
	}
	op, args, _ := strings.Cut(body, "(")
	if op != "STORETOKEN" && op != "UPDATETOKEN" {
		return entry
	}
	txn := ""
	if i := strings.LastIndexByte(args, '|'); i >= 0 {
		txn = args[i:]
	}
	return stamp + "|" + op + "(removed)" + txn
}

func (w *worker) serveChangelog(ctx Context, out http.ResponseWriter, r *http.Request) {
	var last int64
	if decode(r, &last) != nil {
		http.Error(out, "invalid changelog version", http.StatusBadRequest)
		return
	}
	out.Header().Set("Content-Type", "application/msgpack")
	controller := http.NewResponseController(out)
	if controller.Flush() != nil {
		return
	}
	encoder := msgpack.NewEncoder(out)
	_ = w.native.ScanChangelog(ctx, last, func(version int64, entry string) error {
		if err := encoder.Encode(changeRecord{version, publicChange(entry)}); err != nil {
			return err
		}
		return controller.Flush()
	})
}

func (m *rpcMeta) ScanChangelog(ctx Context, last int64, handler func(int64, string) error) error {
	return m.readReply(ctx, "ScanChangelog", last, func(r io.Reader) error {
		decoder := msgpack.NewDecoder(r)
		for {
			var record changeRecord
			if err := decoder.Decode(&record); err != nil {
				return err
			}
			if err := handler(record.Version, record.Entry); err != nil {
				return err
			}
		}
	})
}
