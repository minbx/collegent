// Package remote lets agents work on admin-configured machines over SSH.
//
// The platform generates a key pair per computer (only the public key is
// shown; the private key is stored encrypted) and pins the host key after
// an admin confirms its fingerprint. Commands run directly as the
// configured user: the machine is NOT isolated by the platform, so it
// should be a dedicated VM with an unprivileged account.
package remote

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/minbx/collegent/internal/core"
	"github.com/minbx/collegent/internal/secret"
	"github.com/minbx/collegent/internal/store"
)

var (
	ErrInvalid  = errors.New("invalid remote computer")
	ErrNotFound = errors.New("remote computer not found")
	ErrNotReady = errors.New("remote computer is disabled or its host key is not confirmed")
)

const (
	keyComputers = "remote_computers"
	keyGrants    = "remote_grants"
)

type Store interface {
	GetSetting(ctx context.Context, key string, v any) error
	PutSetting(ctx context.Context, key string, v any) error
}

type stored struct {
	core.RemoteComputer
	KeyEnc      []byte `json:"key_enc"`                // sealed private key (OpenSSH PEM)
	HostKey     []byte `json:"host_key,omitempty"`     // trusted host key (wire format)
	PendingHost []byte `json:"pending_host,omitempty"` // last scanned host key
}

type conn struct {
	client *ssh.Client
	sem    chan struct{}
}

type Manager struct {
	st  Store
	box *secret.Box
	log *slog.Logger

	mu     sync.Mutex
	comps  []stored
	grants map[string][]string // team ID -> computer IDs
	conns  map[string]*conn
	homes  map[string]string // remote home directories, per connection
	signer map[string]ssh.Signer
}

func New(ctx context.Context, st Store, box *secret.Box, log *slog.Logger) (*Manager, error) {
	m := &Manager{st: st, box: box, log: log, grants: map[string][]string{}, conns: map[string]*conn{}, homes: map[string]string{}, signer: map[string]ssh.Signer{}}
	if err := st.GetSetting(ctx, keyComputers, &m.comps); err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	if err := st.GetSetting(ctx, keyGrants, &m.grants); err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}
	if m.grants == nil {
		m.grants = map[string][]string{}
	}
	for _, c := range m.comps {
		if err := m.loadSigner(c); err != nil {
			log.Error("cannot load remote computer key", "computer", c.ID, "err", err)
		}
	}
	return m, nil
}

func (m *Manager) loadSigner(c stored) error {
	pem, err := m.box.Open(c.KeyEnc, "remote:"+c.ID)
	if err != nil {
		return err
	}
	s, err := ssh.ParsePrivateKey([]byte(pem))
	if err != nil {
		return err
	}
	m.signer[c.ID] = s
	return nil
}

// ---- configuration ----

func (m *Manager) Computers() []core.RemoteComputer {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]core.RemoteComputer, 0, len(m.comps))
	for _, c := range m.comps {
		out = append(out, c.RemoteComputer)
	}
	return out
}

func (m *Manager) Get(id string) (core.RemoteComputer, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.index(id)
	if i < 0 {
		return core.RemoteComputer{}, false
	}
	return m.comps[i].RemoteComputer, true
}

func (m *Manager) index(id string) int {
	return slices.IndexFunc(m.comps, func(c stored) bool { return c.ID == id })
}

var (
	idPattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
	userPattern = regexp.MustCompile(`^[a-z_][a-z0-9_.-]{0,31}$`)
	hostPattern = regexp.MustCompile(`^[A-Za-z0-9.:\[\]-]{1,253}$`)
)

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

func validate(c *core.RemoteComputer) error {
	c.ID, c.Name, c.Host, c.User = strings.TrimSpace(c.ID), strings.TrimSpace(c.Name), strings.TrimSpace(c.Host), strings.TrimSpace(c.User)
	c.BaseDir, c.Description = strings.TrimSpace(c.BaseDir), strings.TrimSpace(c.Description)
	if c.BaseDir == "" {
		c.BaseDir = "collegent"
	}
	if c.Port == 0 {
		c.Port = 22
	}
	if c.TimeoutSec == 0 {
		c.TimeoutSec = 300
	}
	if c.MaxSessions == 0 {
		c.MaxSessions = 4
	}
	switch {
	case !idPattern.MatchString(c.ID):
		return invalid("The ID may contain only lowercase letters, digits and -, at most 40 characters")
	case c.Name == "":
		return invalid("The name is required")
	case !hostPattern.MatchString(c.Host):
		return invalid("Invalid host address")
	case c.Port < 1 || c.Port > 65535:
		return invalid("Invalid port")
	case !userPattern.MatchString(c.User):
		return invalid("Invalid username")
	case c.User == "root":
		return invalid("Signing in as root is not allowed: create a dedicated account for the agents (it may have sudo if needed)")
	case strings.ContainsAny(c.BaseDir, "'\"`$\\\n") || strings.Contains(c.BaseDir, ".."):
		return invalid("The working directory cannot contain quotes, $, backslashes or ..")
	case c.TimeoutSec < 5 || c.TimeoutSec > 3600:
		return invalid("The time limit per command must be between 5 and 3600 seconds")
	case c.MaxSessions < 1 || c.MaxSessions > 32:
		return invalid("The number of commands at once must be between 1 and 32")
	case len([]rune(c.Description)) > 2000:
		return invalid("The description is too long")
	}
	return nil
}

func (m *Manager) persist(ctx context.Context, comps []stored, grants map[string][]string) error {
	if err := m.st.PutSetting(ctx, keyComputers, comps); err != nil {
		return err
	}
	return m.st.PutSetting(ctx, keyGrants, grants)
}

// Save creates (with a new key pair) or updates a computer. Changing the
// host or port clears the trusted host key.
func (m *Manager) Save(ctx context.Context, in core.RemoteComputer, create bool) (core.RemoteComputer, error) {
	if err := validate(&in); err != nil {
		return in, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.index(in.ID)
	switch {
	case create && i >= 0:
		return in, invalid("ID %q already exists", in.ID)
	case !create && i < 0:
		return in, ErrNotFound
	}
	next := slices.Clone(m.comps)
	var rec stored
	if create {
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return in, err
		}
		block, err := ssh.MarshalPrivateKey(priv, "collegent "+in.ID)
		if err != nil {
			return in, err
		}
		enc, err := m.box.Seal(string(pemEncode(block)), "remote:"+in.ID)
		if err != nil {
			return in, err
		}
		sshPub, err := ssh.NewPublicKey(pub)
		if err != nil {
			return in, err
		}
		in.PublicKey = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub))) + " collegent-" + in.ID
		in.HostFingerprint, in.HostKeyType, in.PendingFingerprint, in.PendingKeyType = "", "", "", ""
		rec = stored{RemoteComputer: in, KeyEnc: enc}
		next = append(next, rec)
	} else {
		old := next[i]
		in.PublicKey = old.PublicKey
		rec = stored{RemoteComputer: in, KeyEnc: old.KeyEnc, HostKey: old.HostKey, PendingHost: old.PendingHost}
		rec.HostFingerprint, rec.HostKeyType = old.HostFingerprint, old.HostKeyType
		rec.PendingFingerprint, rec.PendingKeyType = old.PendingFingerprint, old.PendingKeyType
		if old.Host != in.Host || old.Port != in.Port {
			rec.HostKey, rec.HostFingerprint, rec.HostKeyType = nil, "", ""
			rec.PendingHost, rec.PendingFingerprint, rec.PendingKeyType = nil, "", ""
		}
		next[i] = rec
	}
	if err := m.persist(ctx, next, m.grants); err != nil {
		return in, err
	}
	m.comps = next
	if create {
		if err := m.loadSigner(rec); err != nil {
			return in, err
		}
	}
	m.dropConn(in.ID)
	return rec.RemoteComputer, nil
}

func (m *Manager) Delete(ctx context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.index(id)
	if i < 0 {
		return ErrNotFound
	}
	next := slices.Delete(slices.Clone(m.comps), i, i+1)
	grants := map[string][]string{}
	for team, ids := range m.grants {
		if kept := slices.DeleteFunc(slices.Clone(ids), func(x string) bool { return x == id }); len(kept) > 0 {
			grants[team] = kept
		}
	}
	if err := m.persist(ctx, next, grants); err != nil {
		return err
	}
	m.comps, m.grants = next, grants
	m.dropConn(id)
	delete(m.signer, id)
	return nil
}

// ---- host keys ----

var errScanned = errors.New("host key captured")

// preferredHostKeys asks servers for an ED25519 host key first, which is
// what admins usually compare against.
var preferredHostKeys = []string{
	ssh.KeyAlgoED25519, ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521, ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256,
}

// algorithmsFor makes the server present the pinned key's type.
func algorithmsFor(k ssh.PublicKey) []string {
	if k.Type() == ssh.KeyAlgoRSA {
		return []string{ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256, ssh.KeyAlgoRSA}
	}
	return []string{k.Type()}
}

// keyLabel names a key type as ssh-keygen -l prints it.
func keyLabel(k ssh.PublicKey) string {
	switch t := k.Type(); {
	case t == ssh.KeyAlgoED25519:
		return "ED25519"
	case strings.HasPrefix(t, "ecdsa-"):
		return "ECDSA"
	case t == ssh.KeyAlgoRSA:
		return "RSA"
	default:
		return t
	}
}

// ScanHostKey connects once to read the host key; it becomes trusted only
// after ConfirmHostKey with the same fingerprint.
func (m *Manager) ScanHostKey(ctx context.Context, id string) (string, error) {
	c, ok := m.Get(id)
	if !ok {
		return "", ErrNotFound
	}
	var seen ssh.PublicKey
	cfg := &ssh.ClientConfig{
		User: c.User,
		Auth: []ssh.AuthMethod{},
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			seen = key
			return errScanned
		},
		HostKeyAlgorithms: preferredHostKeys,
		Timeout:           10 * time.Second,
	}
	_, err := dial(ctx, c, cfg)
	if seen == nil {
		return "", fmt.Errorf("无法连接 %s：%v", c.Host, err)
	}
	fp := ssh.FingerprintSHA256(seen)
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.index(id)
	if i < 0 {
		return "", ErrNotFound
	}
	next := slices.Clone(m.comps)
	next[i].PendingHost, next[i].PendingFingerprint, next[i].PendingKeyType = seen.Marshal(), fp, keyLabel(seen)
	if err := m.persist(ctx, next, m.grants); err != nil {
		return "", err
	}
	m.comps = next
	return fp, nil
}

// ConfirmHostKey trusts the scanned host key if the fingerprint matches
// what the admin confirmed.
func (m *Manager) ConfirmHostKey(ctx context.Context, id, fingerprint string) (core.RemoteComputer, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	i := m.index(id)
	if i < 0 {
		return core.RemoteComputer{}, ErrNotFound
	}
	c := m.comps[i]
	if c.PendingFingerprint == "" || strings.TrimSpace(fingerprint) != c.PendingFingerprint {
		return c.RemoteComputer, invalid("The fingerprint does not match, or the host fingerprint has not been fetched yet")
	}
	next := slices.Clone(m.comps)
	next[i].HostKey, next[i].HostFingerprint, next[i].HostKeyType = c.PendingHost, c.PendingFingerprint, c.PendingKeyType
	next[i].PendingHost, next[i].PendingFingerprint, next[i].PendingKeyType = nil, "", ""
	if err := m.persist(ctx, next, m.grants); err != nil {
		return c.RemoteComputer, err
	}
	m.comps = next
	m.dropConn(id)
	return next[i].RemoteComputer, nil
}

// ---- grants ----

// Grant authorizes a team to use a computer.
func (m *Manager) Grant(ctx context.Context, teamID, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.index(id) < 0 {
		return ErrNotFound
	}
	if slices.Contains(m.grants[teamID], id) {
		return nil
	}
	grants := cloneGrants(m.grants)
	grants[teamID] = append(grants[teamID], id)
	if err := m.st.PutSetting(ctx, keyGrants, grants); err != nil {
		return err
	}
	m.grants = grants
	return nil
}

func (m *Manager) Revoke(ctx context.Context, teamID, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	grants := cloneGrants(m.grants)
	grants[teamID] = slices.DeleteFunc(grants[teamID], func(x string) bool { return x == id })
	if len(grants[teamID]) == 0 {
		delete(grants, teamID)
	}
	if err := m.st.PutSetting(ctx, keyGrants, grants); err != nil {
		return err
	}
	m.grants = grants
	return nil
}

func cloneGrants(g map[string][]string) map[string][]string {
	out := make(map[string][]string, len(g))
	for k, v := range g {
		out[k] = slices.Clone(v)
	}
	return out
}

// Grants returns team ID -> computer IDs.
func (m *Manager) Grants() map[string][]string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return cloneGrants(m.grants)
}

// ForTeam lists the ready computers a team may use.
func (m *Manager) ForTeam(teamID string) []core.RemoteComputer {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []core.RemoteComputer
	for _, id := range m.grants[teamID] {
		if i := m.index(id); i >= 0 && m.comps[i].Ready() {
			out = append(out, m.comps[i].RemoteComputer)
		}
	}
	return out
}

// ---- connections ----

func dial(ctx context.Context, c core.RemoteComputer, cfg *ssh.ClientConfig) (*ssh.Client, error) {
	addr := net.JoinHostPort(strings.Trim(c.Host, "[]"), strconv.Itoa(c.Port))
	d := net.Dialer{Timeout: 10 * time.Second}
	nc, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, err
	}
	_ = nc.SetDeadline(time.Now().Add(20 * time.Second))
	sc, chans, reqs, err := ssh.NewClientConn(nc, addr, cfg)
	if err != nil {
		nc.Close()
		return nil, err
	}
	_ = nc.SetDeadline(time.Time{})
	return ssh.NewClient(sc, chans, reqs), nil
}

func (m *Manager) dropConn(id string) {
	delete(m.homes, id)
	if c, ok := m.conns[id]; ok {
		_ = c.client.Close()
		delete(m.conns, id)
	}
}

// session opens an SSH session on a ready computer, waiting for a free
// slot; release must be called.
func (m *Manager) session(ctx context.Context, id string) (*ssh.Session, core.RemoteComputer, func(), error) {
	m.mu.Lock()
	i := m.index(id)
	if i < 0 {
		m.mu.Unlock()
		return nil, core.RemoteComputer{}, nil, ErrNotFound
	}
	rec := m.comps[i]
	if !rec.Ready() || rec.HostKey == nil {
		m.mu.Unlock()
		return nil, rec.RemoteComputer, nil, ErrNotReady
	}
	signer := m.signer[id]
	cn := m.conns[id]
	m.mu.Unlock()
	if signer == nil {
		return nil, rec.RemoteComputer, nil, errors.New("this computer's key cannot be decrypted; recreate it")
	}
	if cn == nil {
		hostKey, err := ssh.ParsePublicKey(rec.HostKey)
		if err != nil {
			return nil, rec.RemoteComputer, nil, err
		}
		client, err := dial(ctx, rec.RemoteComputer, &ssh.ClientConfig{
			User: rec.User, Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)},
			HostKeyCallback: ssh.FixedHostKey(hostKey), HostKeyAlgorithms: algorithmsFor(hostKey), Timeout: 15 * time.Second,
		})
		if err != nil {
			return nil, rec.RemoteComputer, nil, fmt.Errorf("cannot connect to %s: %w", rec.Name, err)
		}
		m.mu.Lock()
		if existing := m.conns[id]; existing != nil {
			_ = client.Close()
			cn = existing
		} else {
			cn = &conn{client: client, sem: make(chan struct{}, rec.MaxSessions)}
			m.conns[id] = cn
		}
		m.mu.Unlock()
	}
	select {
	case cn.sem <- struct{}{}:
	case <-ctx.Done():
		return nil, rec.RemoteComputer, nil, ctx.Err()
	}
	s, err := cn.client.NewSession()
	if err != nil {
		<-cn.sem
		// The connection may have died: forget it so the next call redials.
		m.mu.Lock()
		if m.conns[id] == cn {
			m.dropConn(id)
		}
		m.mu.Unlock()
		return nil, rec.RemoteComputer, nil, fmt.Errorf("remote session: %w", err)
	}
	return s, rec.RemoteComputer, func() { s.Close(); <-cn.sem }, nil
}

// Close closes all connections.
func (m *Manager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for id := range m.conns {
		m.dropConn(id)
	}
}
