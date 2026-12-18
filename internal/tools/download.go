package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/minbx/collegent/internal/fetcher"
)

// Downloaded is a raw file fetched for an agent's sandbox. It is recorded
// as a source so it can be cited like a web page.
type Downloaded struct {
	SourceID    string
	URL         string // final URL
	ContentType string
	Filename    string
	Data        []byte
}

// Downloader fetches raw files through the fetcher service.
type Downloader struct {
	FetcherURL string
	Store      SourceStore
	Policy     DomainPolicy
	Client     *http.Client
}

func NewDownloader(fetcherURL string, store SourceStore, policy DomainPolicy) *Downloader {
	return &Downloader{FetcherURL: strings.TrimRight(fetcherURL, "/"), Store: store, Policy: policy, Client: &http.Client{Timeout: 3 * time.Minute}}
}

// Check reports why a URL may not be downloaded ("" when it may).
func (d *Downloader) Check(rawURL string) string {
	return d.Policy.Check(rawURL)
}

// Record saves a file an agent's computer downloaded itself as a source: its
// text when it is a text file (text, at most a megabyte or so), else a line
// describing it.
func (d *Downloader) Record(ctx context.Context, env Env, rawURL, finalURL, filename, contentType string, size int64, text string) (string, error) {
	content := fmt.Sprintf("（文件 %s，%s，%d KB，已保存到智能体的电脑）", filename, contentType, size>>10)
	if text != "" && utf8.ValidString(text) && !strings.ContainsRune(text[:min(len(text), 8000)], 0) {
		content = text
	}
	title := filename
	if title == "" {
		title = finalURL
	}
	src, err := d.Store.InsertSource(ctx, env.RunID, env.ConversationID, rawURL, finalURL, title, content)
	if err != nil {
		return "", fmt.Errorf("save source: %w", err)
	}
	return src.ID, nil
}

func (d *Downloader) Download(ctx context.Context, env Env, rawURL string) (Downloaded, error) {
	if why := d.Policy.Check(rawURL); why != "" {
		return Downloaded{}, errors.New(why)
	}
	body, _ := json.Marshal(fetcher.Request{URL: rawURL})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.FetcherURL+"/download", strings.NewReader(string(body)))
	if err != nil {
		return Downloaded{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := d.Client.Do(req)
	if err != nil {
		return Downloaded{}, fmt.Errorf("fetcher unavailable: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&e)
		if e.Error == "" {
			e.Error = fmt.Sprintf("fetcher: HTTP %d", resp.StatusCode)
		}
		return Downloaded{}, errors.New(e.Error)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, fetcher.MaxDownloadBytes+1))
	if err != nil {
		return Downloaded{}, err
	}
	out := Downloaded{URL: resp.Header.Get("X-Final-URL"), ContentType: resp.Header.Get("X-Content-Type"), Data: data}
	if out.URL == "" {
		out.URL = rawURL
	}
	if why := d.Policy.Check(out.URL); why != "" {
		return Downloaded{}, fmt.Errorf("the file redirected to %s: %s", out.URL, why)
	}
	out.Filename, _ = url.QueryUnescape(resp.Header.Get("X-Filename"))
	// The source record keeps the text of text files; binary files are
	// described, their content lives in the sandbox.
	content := fmt.Sprintf("（文件 %s，%s，%d KB，已保存到智能体的沙箱）", out.Filename, out.ContentType, len(data)>>10)
	if utf8.Valid(data) && !strings.ContainsRune(string(data[:min(len(data), 8000)]), 0) {
		content = string(data)
	}
	title := out.Filename
	if title == "" {
		title = out.URL
	}
	src, err := d.Store.InsertSource(ctx, env.RunID, env.ConversationID, rawURL, out.URL, title, content)
	if err != nil {
		return Downloaded{}, fmt.Errorf("save source: %w", err)
	}
	out.SourceID = src.ID
	return out, nil
}
