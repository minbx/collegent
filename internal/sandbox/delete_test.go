package sandbox

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestDeleteRemovesNASFilesOnly(t *testing.T) {
	m := &Manager{cfg: Config{DataRoot: t.TempDir()}}
	const run = "01a1d374-587a-7a60-bf76-b1bbe52fc822"
	nas := m.nasDir(run)
	if err := os.MkdirAll(filepath.Join(nas, "contracts", "old"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"contracts/old/IUniswapV2Pair.sol", "contracts/Keep.sol"} {
		if err := os.WriteFile(filepath.Join(nas, f), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()
	member := Who{Run: run, Agent: "member-1", Access: AccessMember}

	if err := m.Delete(ctx, DeleteRequest{Who: member, Path: "/nas/contracts/old/IUniswapV2Pair.sol"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(nas, "contracts", "old")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a directory left empty goes too")
	}
	if _, err := os.Stat(filepath.Join(nas, "contracts", "Keep.sol")); err != nil {
		t.Fatal("other files stay")
	}
	if err := m.Delete(ctx, DeleteRequest{Who: member, Path: "/nas/contracts/old/IUniswapV2Pair.sol"}); err != nil {
		t.Fatalf("deleting what is not there is not an error: %v", err)
	}
	if err := m.Delete(ctx, DeleteRequest{Who: member, Path: "/nas/contracts"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("a directory is not deleted: %v", err)
	}
	if err := m.Delete(ctx, DeleteRequest{Who: member, Path: "/workspace/x"}); !errors.Is(err, ErrDenied) {
		t.Fatalf("only the NAS: %v", err)
	}
	leader := Who{Run: run, Agent: "leader", Access: AccessNASRead}
	if err := m.Delete(ctx, DeleteRequest{Who: leader, Path: "/nas/contracts/Keep.sol"}); !errors.Is(err, ErrDenied) {
		t.Fatalf("read-only access deletes nothing: %v", err)
	}
	if err := m.Delete(ctx, DeleteRequest{Who: member, Path: "/nas/../../etc/passwd"}); err == nil {
		if _, statErr := os.Stat(filepath.Join(nas, "etc")); statErr == nil {
			t.Fatal("no escape from the NAS")
		}
	}
}
