package sandbox

import (
	"context"
	"path/filepath"
	"testing"
)

// auto never moves agents out of their containers: with Docker unusable it is
// an error, not a quiet switch to running commands on this machine.
func TestAutoWithoutDockerFails(t *testing.T) {
	cfg := Config{DataRoot: t.TempDir(), Socket: filepath.Join(t.TempDir(), "no-docker.sock"), Image: "x"}
	m, err := newManagerFor(context.Background(), cfg, ModeAuto)
	if err == nil {
		t.Fatalf("auto without Docker should fail, got a manager in mode %q", m.runtime)
	}
}

// There is no mode without containers any more.
func TestNativeIsNotAMode(t *testing.T) {
	if ValidMode("native") {
		t.Fatal("native is still a valid sandbox mode")
	}
	if _, err := newManagerFor(context.Background(), Config{DataRoot: t.TempDir()}, "native"); err == nil {
		t.Fatal("native should be refused")
	}
}
