package console

import (
	"testing"

	"juicefs-console/internal/filesystem"
	"juicefs-console/internal/jfsclient"
)

func TestScopeValidation(t *testing.T) {
	p := filesystem.Profile{Name: "test-volume"}
	if checkAction(action{Op: "repair", Confirm: "wrong", Path: "/"}, p) == nil {
		t.Fatal("wrong volume name accepted")
	}
	if _, err := jfsclient.ParseACL("u::7,g::5,o::0,m::5,u:2:7,u:2:4"); err == nil {
		t.Fatal("duplicate ACL principal accepted")
	}
}
