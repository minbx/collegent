package remote

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/secret"
	"github.com/minbx/collegent/internal/store"
)

type memStore map[string][]byte

func (m memStore) GetSetting(_ context.Context, k string, v any) error {
	b, ok := m[k]
	if !ok {
		return store.ErrNotFound
	}
	return json.Unmarshal(b, v)
}

func (m memStore) PutSetting(_ context.Context, k string, v any) error {
	b, err := json.Marshal(v)
	m[k] = b
	return err
}

// testServer is a minimal SSH server that runs exec requests with sh in
// a temporary home directory, accepting one client key.
type testServer struct {
	addr      string
	hostKey   ssh.Signer
	extraKeys []ssh.Signer // added before clients connect
	home      string
	ln        net.Listener
}

func startServer(t *testing.T, clientKey string, extra ...ssh.Signer) *testServer {
	t.Helper()
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	hk, _ := ssh.NewSignerFromKey(priv)
	allowed, _, _, _, err := ssh.ParseAuthorizedKey([]byte(clientKey))
	if err != nil {
		t.Fatal(err)
	}
	cfg := &ssh.ServerConfig{PublicKeyCallback: func(_ ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
		if string(k.Marshal()) == string(allowed.Marshal()) {
			return nil, nil
		}
		return nil, errors.New("denied")
	}}
	cfg.AddHostKey(hk)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := &testServer{addr: ln.Addr().String(), hostKey: hk, extraKeys: extra, home: t.TempDir(), ln: ln}
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			go s.serve(nc, cfg)
		}
	}()
	t.Cleanup(func() { ln.Close() })
	return s
}

func (s *testServer) serve(nc net.Conn, base *ssh.ServerConfig) {
	cfg := *base
	for _, k := range s.extraKeys {
		cfg.AddHostKey(k)
	}
	_, chans, reqs, err := ssh.NewServerConn(nc, &cfg)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(reqs)
	for nch := range chans {
		ch, creqs, err := nch.Accept()
		if err != nil {
			continue
		}
		go func() {
			defer ch.Close()
			for req := range creqs {
				if req.Type != "exec" {
					_ = req.Reply(false, nil)
					continue
				}
				n := binary.BigEndian.Uint32(req.Payload[:4])
				cmdline := string(req.Payload[4 : 4+n])
				_ = req.Reply(true, nil)
				cmd := exec.Command("sh", "-c", cmdline)
				cmd.Dir, cmd.Env = s.home, []string{"HOME=" + s.home, "PATH=" + os.Getenv("PATH")}
				cmd.Stdout, cmd.Stderr = ch, ch.Stderr()
				in, _ := cmd.StdinPipe()
				go func() { _, _ = io.Copy(in, ch); in.Close() }()
				code := 0
				if err := cmd.Run(); err != nil {
					var ee *exec.ExitError
					if errors.As(err, &ee) {
						code = ee.ExitCode()
						if code < 0 {
							code = 137
						}
					}
				}
				status := make([]byte, 4)
				binary.BigEndian.PutUint32(status, uint32(code))
				_, _ = ch.SendRequest("exit-status", false, status)
				return
			}
		}()
	}
}

func newManager(t *testing.T) (*Manager, memStore) {
	t.Helper()
	box, _ := secret.New("test-secret-test-secret-test-secret")
	st := memStore{}
	m, err := New(context.Background(), st, box, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.Close)
	return m, st
}

func hostPort(addr string) (string, int) {
	h, p, _ := net.SplitHostPort(addr)
	n, _ := strconv.Atoi(p)
	return h, n
}

const run1 = "01a1c6a0-fdc4-7956-b438-8a80264a9c9a"

func setup(t *testing.T) (*Manager, *testServer, core.RemoteComputer) {
	t.Helper()
	m, _ := newManager(t)
	ctx := context.Background()
	c, err := m.Save(ctx, core.RemoteComputer{ID: "lab", Name: "实验室机器", Host: "127.0.0.1", Port: 1, User: "agent", TimeoutSec: 5, Enabled: true}, true)
	if err != nil {
		t.Fatal(err)
	}
	srv := startServer(t, c.PublicKey)
	c.Host, c.Port = hostPort(srv.addr)
	if c, err = m.Save(ctx, c, false); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Exec(ctx, Where{"lab", run1, "member-1"}, "true"); !errors.Is(err, ErrNotReady) {
		t.Fatalf("an unconfirmed host key must block use: %v", err)
	}
	fp, err := m.ScanHostKey(ctx, "lab")
	if err != nil || fp != ssh.FingerprintSHA256(srv.hostKey.PublicKey()) {
		t.Fatalf("scan: %v %s", err, fp)
	}
	if c, _ := m.Get("lab"); c.PendingKeyType != "ED25519" {
		t.Fatalf("key type: %q", c.PendingKeyType)
	}
	if _, err := m.ConfirmHostKey(ctx, "lab", "SHA256:wrong"); !errors.Is(err, ErrInvalid) {
		t.Fatal("a different fingerprint must be refused")
	}
	if c, err = m.ConfirmHostKey(ctx, "lab", fp); err != nil || !c.Ready() {
		t.Fatalf("confirm: %v %+v", err, c)
	}
	return m, srv, c
}

func TestRunFilesAndSharedDirectory(t *testing.T) {
	m, srv, _ := setup(t)
	ctx := context.Background()
	a, b := Where{"lab", run1, "member-1"}, Where{"lab", run1, "member-2"}
	res, err := m.Exec(ctx, a, `echo hello; pwd; echo "$NAS"`)
	if err != nil || res.ExitCode != 0 || !strings.Contains(res.Stdout, "hello") || !strings.Contains(res.Stdout, "collegent/runs/"+run1+"/member-1") {
		t.Fatalf("exec: %v %+v", err, res)
	}
	if res, _ := m.Exec(ctx, a, "exit 7"); res.ExitCode != 7 {
		t.Fatalf("exit code: %+v", res)
	}
	if _, err := m.Write(ctx, a, "/nas/shared.txt", []byte("给队友 it's shared")); err != nil {
		t.Fatal(err)
	}
	f, err := m.Read(ctx, b, "nas/shared.txt", 0)
	if err != nil || f.Text != "给队友 it's shared" || f.Size != int64(len("给队友 it's shared")) {
		t.Fatalf("teammates share the run's NAS: %v %+v", err, f)
	}
	if _, err := m.Write(ctx, a, "sub/dir/data.bin", []byte{0, 1, 2}); err != nil {
		t.Fatal(err)
	}
	if f, _ := m.Read(ctx, a, "sub/dir/data.bin", 0); !f.Binary {
		t.Fatal("binary file not detected")
	}
	if _, err := m.Read(ctx, b, "sub/dir/data.bin", 0); err == nil {
		t.Fatal("relative paths are in each agent's own workspace")
	}
	dir, es, err := m.ListFiles(ctx, a, "")
	if err != nil || len(es) < 3 || !strings.HasSuffix(dir, "/member-1") {
		t.Fatalf("list: %v %s %+v", err, dir, es)
	}
	if _, err := os.Stat(srv.home + "/collegent/runs/" + run1 + "/member-1/sub/dir/data.bin"); errors.Is(err, fs.ErrNotExist) {
		t.Fatal("file not under the agent's workspace on the machine")
	}
	// Commands reach the team's directory through ./nas too.
	if res, err := m.Exec(ctx, b, "cat nas/shared.txt"); err != nil || res.Stdout != "给队友 it's shared" || len(res.Warnings) != 0 {
		t.Fatalf("./nas in a command: %v %+v", err, res)
	}
}

func TestCommandWarnings(t *testing.T) {
	for cmd, want := range map[string]int{
		"ls /nas/report":                      1,
		"cp out.md /nas":                      1,
		"cat \"/nas/a.txt\"":                  1,
		"sudo ln -s /home/u/runs/x/nas /nas":  1,
		"cd $NAS && ls":                       0,
		"ls nas/report":                       0,
		"cat /data/nas/x /home/u/nas2":        0,
		"echo pseudo sudoers":                 0,
		"apt list && sudo apt-get install jq": 0,
	} {
		if got := len(commandWarnings(cmd)); got != want {
			t.Errorf("%q: %d warnings, want %d: %v", cmd, got, want, commandWarnings(cmd))
		}
	}
}

func TestTimeoutKillsCommand(t *testing.T) {
	m, _, _ := setup(t)
	start := time.Now()
	res, err := m.Exec(context.Background(), Where{"lab", run1, "member-1"}, "sleep 60")
	if err != nil || !res.TimedOut || time.Since(start) > 20*time.Second {
		t.Fatalf("timeout: %v %+v after %s", err, res, time.Since(start))
	}
}

func TestChangedHostKeyIsRefused(t *testing.T) {
	m, srv, c := setup(t)
	ctx := context.Background()
	if _, err := m.Exec(ctx, Where{"lab", run1, "member-1"}, "true"); err != nil {
		t.Fatal(err)
	}
	// Another machine answers on a new address with a different host key.
	other := startServer(t, c.PublicKey)
	_ = srv
	m.mu.Lock()
	i := m.index("lab")
	m.comps[i].Host, m.comps[i].Port = hostPort(other.addr)
	m.dropConn("lab")
	m.mu.Unlock()
	if _, err := m.Exec(ctx, Where{"lab", run1, "member-1"}, "true"); err == nil || !strings.Contains(err.Error(), "host key") {
		t.Fatalf("a different host key must be refused: %v", err)
	}
}

func TestGrantsAndValidation(t *testing.T) {
	m, _, _ := setup(t)
	ctx := context.Background()
	if len(m.ForTeam("t1")) != 0 {
		t.Fatal("no grants yet")
	}
	if err := m.Grant(ctx, "t1", "lab"); err != nil {
		t.Fatal(err)
	}
	if err := m.Grant(ctx, "t1", "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatal("granting an unknown computer must fail")
	}
	if got := m.ForTeam("t1"); len(got) != 1 || got[0].ID != "lab" {
		t.Fatalf("grants: %+v", got)
	}
	c, _ := m.Get("lab")
	c.Enabled = false
	if _, err := m.Save(ctx, c, false); err != nil {
		t.Fatal(err)
	}
	if len(m.ForTeam("t1")) != 0 {
		t.Fatal("a disabled computer must not be offered")
	}
	if err := m.Revoke(ctx, "t1", "lab"); err != nil || len(m.Grants()) != 0 {
		t.Fatalf("revoke: %v %v", err, m.Grants())
	}
	_ = m.Grant(ctx, "t2", "lab")
	if err := m.Delete(ctx, "lab"); err != nil || len(m.Grants()) != 0 {
		t.Fatal("deleting a computer removes its grants")
	}
	for name, bad := range map[string]core.RemoteComputer{
		"root":   {ID: "x", Name: "x", Host: "h", User: "root"},
		"host":   {ID: "x", Name: "x", Host: "h; rm", User: "u"},
		"base":   {ID: "x", Name: "x", Host: "h", User: "u", BaseDir: "$(id)"},
		"dotdot": {ID: "x", Name: "x", Host: "h", User: "u", BaseDir: "../etc"},
	} {
		if _, err := m.Save(ctx, bad, true); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestKeyIsSealed(t *testing.T) {
	m, st := newManager(t)
	if _, err := m.Save(context.Background(), core.RemoteComputer{ID: "k", Name: "k", Host: "h", User: "u"}, true); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(st[keyComputers]), "PRIVATE KEY") {
		t.Fatal("private key stored in clear")
	}
}

// A server with several host keys must be pinned on its ED25519 key, and
// later connections must ask for that same key type.
func TestPrefersED25519HostKey(t *testing.T) {
	m, _ := newManager(t)
	ctx := context.Background()
	c, _ := m.Save(ctx, core.RemoteComputer{ID: "multi", Name: "m", Host: "127.0.0.1", User: "agent", Enabled: true}, true)
	// The server also has an ECDSA key that the library would otherwise prefer.
	ec, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	ecSigner, _ := ssh.NewSignerFromKey(ec)
	srv := startServer(t, c.PublicKey, ecSigner)
	c.Host, c.Port = hostPort(srv.addr)
	_, _ = m.Save(ctx, c, false)
	fp, err := m.ScanHostKey(ctx, "multi")
	if err != nil || fp != ssh.FingerprintSHA256(srv.hostKey.PublicKey()) {
		t.Fatalf("must pin the ED25519 key: %v %s", err, fp)
	}
	if _, err := m.ConfirmHostKey(ctx, "multi", fp); err != nil {
		t.Fatal(err)
	}
	if res, err := m.Exec(ctx, Where{"multi", run1, "member-1"}, "echo ok"); err != nil || !strings.Contains(res.Stdout, "ok") {
		t.Fatalf("connect with the pinned key type: %v %+v", err, res)
	}
}

func TestPullTeamDirectory(t *testing.T) {
	m, srv, _ := setup(t)
	ctx := context.Background()
	a := Where{"lab", run1, "member-1"}
	files := func(tgz []byte) map[string]string {
		t.Helper()
		out := map[string]string{}
		if tgz == nil {
			return out
		}
		zr, err := gzip.NewReader(bytes.NewReader(tgz))
		if err != nil {
			t.Fatal(err)
		}
		tr := tar.NewReader(zr)
		for {
			h, err := tr.Next()
			if err == io.EOF {
				return out
			}
			if err != nil {
				t.Fatal(err)
			}
			b, _ := io.ReadAll(tr)
			out[strings.TrimPrefix(h.Name, "./")] = string(b)
		}
	}
	if _, err := m.Exec(ctx, a, `mkdir -p "$NAS/report" "$NAS/.git" && echo 报告 > "$NAS/report/a.md" && printf '\000\001' > nas/b.bin && echo x > "$NAS/.git/HEAD"`); err != nil {
		t.Fatal(err)
	}
	pull, err := m.PullNAS(ctx, a)
	got := files(pull.Archive)
	if err != nil || got["report/a.md"] != "报告\n" || got["b.bin"] != "\x00\x01" || len(got) != 2 {
		t.Fatalf("first pull: %v %q", err, got)
	}
	if !pull.Listed || strings.Join(sorted(pull.Files), ",") != "b.bin,report/a.md" {
		t.Fatalf("every file is listed, .git left out: %+v", pull.Files)
	}
	if pull, err := m.PullNAS(ctx, a); err != nil || pull.Archive != nil || len(pull.Files) != 2 {
		t.Fatalf("nothing changed, nothing pulled, still listed: %v %d bytes %v", err, len(pull.Archive), pull.Files)
	}
	time.Sleep(1100 * time.Millisecond) // file times of coarse file systems
	if _, err := m.Exec(ctx, a, `echo 改过 > nas/report/a.md`); err != nil {
		t.Fatal(err)
	}
	if got := files(must(m.PullNAS(ctx, a)).Archive); len(got) != 1 || got["report/a.md"] != "改过\n" {
		t.Fatalf("only the changed file: %q", got)
	}
	// Deleted and moved files are gone from the list.
	if _, err := m.Exec(ctx, a, `rm nas/b.bin && mkdir -p nas/old && mv nas/report/a.md nas/old/a.md`); err != nil {
		t.Fatal(err)
	}
	if pull := must(m.PullNAS(ctx, a)); strings.Join(pull.Files, ",") != "old/a.md" {
		t.Fatalf("after rm and mv: %v", pull.Files)
	}

	// Tools installed in the user's home are found.
	if err := os.MkdirAll(srv.home+"/.foundry/bin", 0o755); err != nil {
		t.Fatal(err)
	}
	if res, err := m.Exec(ctx, a, `echo "$PATH"`); err != nil || !strings.Contains(res.Stdout, "/.foundry/bin") {
		t.Fatalf("PATH: %v %q", err, res.Stdout)
	}
}

func must(p NASPull, err error) NASPull {
	if err != nil {
		panic(err)
	}
	return p
}

func sorted(s []string) []string {
	out := append([]string(nil), s...)
	sort.Strings(out)
	return out
}
