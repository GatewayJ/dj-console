package jfsclient

import (
	"strings"
	"testing"
)

func TestRestoreOutput(t *testing.T) {
	b := commandOutput{tail: tail{limit: 30}, restore: true}
	b.Write([]byte("<WARNING>: The latency to database is too high\n"))
	if b.failed {
		t.Fatal("unrelated warning marked restore failed")
	}
	b.Write([]byte("<WAR"))
	b.Write([]byte("NING>: restore 1-file: target already exists\n"))
	b.Write([]byte(strings.Repeat("done", 64)))
	if !b.failed {
		t.Fatal("restore conflict was lost when output was truncated")
	}
}
