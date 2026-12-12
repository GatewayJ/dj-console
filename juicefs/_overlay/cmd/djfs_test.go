package cmd

import (
	"strings"
	"testing"
)

func TestDJFSCLIIdentity(t *testing.T) {
	app := newDJFSApp()
	if app.Name != "djfs" || app.Version != djfsRelease || app.Version == "" {
		t.Fatalf("CLI identity: name=%q version=%q", app.Name, app.Version)
	}
	if mount := app.Command("mount"); mount == nil || !strings.Contains(mount.Description, "djfs mount --token-file") {
		t.Fatal("mount help omitted the volume token example")
	}
	for _, command := range app.Commands {
		if strings.Contains(command.Description, "juicefs "+command.Name+" ") {
			t.Errorf("%s help uses the upstream executable", command.Name)
		}
	}
	for _, path := range []string{"/sbin/mount.djfs", "/sbin/mount.juicefs"} {
		t.Setenv("CALL_VIA_MOUNT", "")
		if !calledViaMount([]string{path}) {
			t.Errorf("mount helper %s was not recognized", path)
		}
	}
}
