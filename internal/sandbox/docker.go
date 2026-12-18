package sandbox

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// docker is a minimal client for the Docker Engine API over its Unix
// socket: just what the sandbox manager needs.
type docker struct {
	hc *http.Client
}

const apiVersion = "/v1.47"

func newDocker(socket string) *docker {
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		},
	}
	return &docker{hc: &http.Client{Transport: tr}}
}

type apiError struct {
	Status  int
	Message string
}

func (e *apiError) Error() string { return fmt.Sprintf("docker API %d: %s", e.Status, e.Message) }

func isNotFound(err error) bool {
	ae, ok := err.(*apiError)
	return ok && ae.Status == http.StatusNotFound
}

func (d *docker) do(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://docker"+apiVersion+path, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := d.hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		var m struct {
			Message string `json:"message"`
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		_ = json.Unmarshal(raw, &m)
		if m.Message == "" {
			m.Message = strings.TrimSpace(string(raw))
		}
		return &apiError{Status: resp.StatusCode, Message: m.Message}
	}
	if out == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

type info struct {
	Runtimes map[string]any `json:"Runtimes"`
}

func (d *docker) info(ctx context.Context) (info, error) {
	var i info
	return i, d.do(ctx, http.MethodGet, "/info", nil, &i)
}

func (d *docker) imageExists(ctx context.Context, image string) (bool, error) {
	err := d.do(ctx, http.MethodGet, "/images/"+url.PathEscape(image)+"/json", nil, nil)
	if isNotFound(err) {
		return false, nil
	}
	return err == nil, err
}

type mountPoint struct {
	Type        string `json:"Type"`
	Name        string `json:"Name"`
	Destination string `json:"Destination"`
}

type containerJSON struct {
	ID     string       `json:"Id"`
	Mounts []mountPoint `json:"Mounts"`
	State  struct {
		Running bool `json:"Running"`
	} `json:"State"`
}

func (d *docker) inspect(ctx context.Context, id string) (containerJSON, error) {
	var c containerJSON
	return c, d.do(ctx, http.MethodGet, "/containers/"+url.PathEscape(id)+"/json", nil, &c)
}

type containerSummary struct {
	ID     string            `json:"Id"`
	Labels map[string]string `json:"Labels"`
}

func (d *docker) list(ctx context.Context, labels ...string) ([]containerSummary, error) {
	f, _ := json.Marshal(map[string][]string{"label": labels})
	var out []containerSummary
	return out, d.do(ctx, http.MethodGet, "/containers/json?all=1&filters="+url.QueryEscape(string(f)), nil, &out)
}

func (d *docker) create(ctx context.Context, name string, spec any) (string, error) {
	var out struct {
		ID string `json:"Id"`
	}
	err := d.do(ctx, http.MethodPost, "/containers/create?name="+url.QueryEscape(name), spec, &out)
	return out.ID, err
}

func (d *docker) start(ctx context.Context, id string) error {
	return d.do(ctx, http.MethodPost, "/containers/"+url.PathEscape(id)+"/start", nil, nil)
}

func (d *docker) remove(ctx context.Context, id string) error {
	err := d.do(ctx, http.MethodDelete, "/containers/"+url.PathEscape(id)+"?force=1&v=0", nil, nil)
	if isNotFound(err) {
		return nil
	}
	return err
}

// execResult is the outcome of a command run inside a container.
type execResult struct {
	ExitCode int
	Stdout   []byte
	Stderr   []byte
	// Truncated reports that output beyond the capture limit was dropped.
	Truncated bool
}

// exec runs cmd in the container and collects up to maxOut bytes of each
// output stream.
func (d *docker) exec(ctx context.Context, id string, cmd []string, user, dir string, maxOut int) (execResult, error) {
	var created struct {
		ID string `json:"Id"`
	}
	err := d.do(ctx, http.MethodPost, "/containers/"+url.PathEscape(id)+"/exec", map[string]any{
		"AttachStdout": true, "AttachStderr": true, "Cmd": cmd, "User": user, "WorkingDir": dir,
	}, &created)
	if err != nil {
		return execResult{}, err
	}
	body, _ := json.Marshal(map[string]any{"Detach": false, "Tty": false})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://docker"+apiVersion+"/exec/"+created.ID+"/start", bytes.NewReader(body))
	if err != nil {
		return execResult{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := d.hc.Do(req)
	if err != nil {
		return execResult{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return execResult{}, &apiError{Status: resp.StatusCode, Message: string(raw)}
	}
	var res execResult
	if err := demux(bufio.NewReader(resp.Body), &res, maxOut); err != nil && ctx.Err() == nil {
		return res, err
	}
	if ctx.Err() != nil {
		return res, ctx.Err()
	}
	ictx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var st struct {
		ExitCode int  `json:"ExitCode"`
		Running  bool `json:"Running"`
	}
	if err := d.do(ictx, http.MethodGet, "/exec/"+created.ID+"/json", nil, &st); err != nil {
		return res, err
	}
	res.ExitCode = st.ExitCode
	return res, nil
}

// demux splits Docker's multiplexed stdout/stderr stream (8-byte frame
// headers) into the two buffers.
func demux(r io.Reader, res *execResult, maxOut int) error {
	hdr := make([]byte, 8)
	for {
		if _, err := io.ReadFull(r, hdr); err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		n := int64(binary.BigEndian.Uint32(hdr[4:]))
		dst := &res.Stdout
		if hdr[0] == 2 {
			dst = &res.Stderr
		}
		room := int64(maxOut - len(*dst))
		if room < 0 {
			room = 0
		}
		take := min(n, room)
		if take > 0 {
			buf := make([]byte, take)
			if _, err := io.ReadFull(r, buf); err != nil {
				return err
			}
			*dst = append(*dst, buf...)
		}
		if rest := n - take; rest > 0 {
			res.Truncated = true
			if _, err := io.CopyN(io.Discard, r, rest); err != nil {
				return err
			}
		}
	}
}
