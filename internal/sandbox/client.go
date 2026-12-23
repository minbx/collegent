package sandbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Client calls the sandbox service.
type Client struct {
	BaseURL string
	HC      *http.Client
}

func NewClient(baseURL string) *Client {
	return &Client{BaseURL: strings.TrimRight(baseURL, "/"), HC: &http.Client{Timeout: 35 * time.Minute}}
}

// ServiceError is an error reported by the sandbox service.
type ServiceError struct {
	Status int
	ErrorBody
}

func (e *ServiceError) Error() string { return e.ErrorBody.Error }

func (c *Client) call(ctx context.Context, method, p string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.BaseURL+p, body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.HC.Do(req)
	if err != nil {
		return fmt.Errorf("sandbox service unavailable: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		se := &ServiceError{Status: resp.StatusCode}
		if json.NewDecoder(resp.Body).Decode(&se.ErrorBody) != nil || se.ErrorBody.Error == "" {
			se.ErrorBody.Error = fmt.Sprintf("sandbox service: HTTP %d", resp.StatusCode)
		}
		return se
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func (c *Client) Status(ctx context.Context) Status {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var st Status
	if err := c.call(ctx, http.MethodGet, "/status", nil, &st); err != nil {
		return Status{Error: err.Error()}
	}
	return st
}

// SetMode switches how sandboxes run on the service (auto|runsc|runc)
// and returns the mode it now uses.
func (c *Client) SetMode(ctx context.Context, mode string) (string, error) {
	var res struct {
		Mode string `json:"mode"`
	}
	err := c.call(ctx, http.MethodPost, "/mode", map[string]string{"mode": mode}, &res)
	return res.Mode, err
}

func (c *Client) Exec(ctx context.Context, r ExecRequest) (ExecResult, error) {
	var res ExecResult
	return res, c.call(ctx, http.MethodPost, "/exec", r, &res)
}

func (c *Client) Read(ctx context.Context, r ReadRequest) (ReadResult, error) {
	var res ReadResult
	return res, c.call(ctx, http.MethodPost, "/files/read", r, &res)
}

func (c *Client) Write(ctx context.Context, r WriteRequest) (string, error) {
	var res struct {
		Path string `json:"path"`
	}
	return res.Path, c.call(ctx, http.MethodPost, "/files/write", r, &res)
}

func (c *Client) Delete(ctx context.Context, r DeleteRequest) error {
	return c.call(ctx, http.MethodPost, "/files/delete", r, nil)
}

func (c *Client) List(ctx context.Context, r ListRequest) ([]Entry, error) {
	var res []Entry
	return res, c.call(ctx, http.MethodPost, "/files/list", r, &res)
}

func (c *Client) Import(ctx context.Context, r ImportRequest) (string, error) {
	var res struct {
		Path string `json:"path"`
	}
	return res.Path, c.call(ctx, http.MethodPost, "/import", r, &res)
}

func (c *Client) Search(ctx context.Context, r SearchRequest) ([]SearchHit, error) {
	var res []SearchHit
	return res, c.call(ctx, http.MethodPost, "/search", r, &res)
}

func (c *Client) Extract(ctx context.Context, r ExtractRequest) (ExtractResult, error) {
	var res ExtractResult
	return res, c.call(ctx, http.MethodPost, "/extract", r, &res)
}

// Tools installs packages for a project (see ToolsRequest).
func (c *Client) Tools(ctx context.Context, r ToolsRequest) (ToolsResult, error) {
	var res ToolsResult
	return res, c.call(ctx, http.MethodPost, "/tools", r, &res)
}

func (c *Client) Release(ctx context.Context, run string) error {
	return c.call(ctx, http.MethodPost, "/runs/"+url.PathEscape(run)+"/release", nil, nil)
}

// Purge stops a run's sandboxes and deletes its files (workspaces and team
// NAS) for good: the run itself was deleted with its project.
func (c *Client) Purge(ctx context.Context, run string) error {
	return c.call(ctx, http.MethodPost, "/runs/"+url.PathEscape(run)+"/purge", nil, nil)
}

// CopyNAS copies run from's team NAS into run to's and returns how many files it copied.
func (c *Client) CopyNAS(ctx context.Context, from, to string) (int, error) {
	var res struct {
		Files int `json:"files"`
	}
	err := c.call(ctx, http.MethodPost, "/runs/"+url.PathEscape(to)+"/copy-nas", map[string]string{"from": from}, &res)
	return res.Files, err
}

func (c *Client) Tree(ctx context.Context, run string) ([]Entry, error) {
	var res []Entry
	return res, c.call(ctx, http.MethodGet, "/runs/"+url.PathEscape(run)+"/tree", nil, &res)
}

// Raw opens a run's file for download; the caller closes the body.
func (c *Client) Raw(ctx context.Context, run, p string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.BaseURL+"/runs/"+url.PathEscape(run)+"/raw?path="+url.QueryEscape(p), nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.HC.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, errors.New("file not found")
	}
	return resp, nil
}
