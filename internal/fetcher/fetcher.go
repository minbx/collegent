// Package fetcher downloads web pages for agents and extracts their main
// text. It refuses to connect to private, loopback, link-local and other
// non-public addresses: the platform runs inside a LAN, and agents read
// untrusted pages that may try to lure them into probing it (SSRF).
//
// The address check runs in the dialer's Control hook, i.e. on the IP that is
// actually being connected to, after DNS resolution and on every redirect
// hop, so DNS rebinding and redirect tricks are covered too.
package fetcher

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	nurl "net/url"
	"regexp"
	"strings"
	"syscall"
	"time"

	readability "codeberg.org/readeck/go-readability/v2"
	"golang.org/x/net/html/charset"
)

type Request struct {
	URL string `json:"url"`
}

type Response struct {
	FinalURL    string `json:"final_url"`
	Status      int    `json:"status"`
	ContentType string `json:"content_type"`
	Title       string `json:"title"`
	Byline      string `json:"byline,omitempty"`
	SiteName    string `json:"site_name,omitempty"`
	Published   string `json:"published,omitempty"`
	Text        string `json:"text"`
	Error       string `json:"error,omitempty"`
}

const (
	maxBodyBytes = 5 << 20
	maxRedirects = 5
	userAgent    = "Mozilla/5.0 (compatible; multiagent-fetcher/0.1)"
)

var ErrBlockedAddress = errors.New("destination address is not allowed (private or non-public network)")

var extraBlocked = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"), // carrier-grade NAT
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"), // NAT64 can map to private v4
	netip.MustParsePrefix("2001:db8::/32"),
}

// IsBlocked reports whether connecting to ip must be refused.
func IsBlocked(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() ||
		ip.IsMulticast() {
		return true
	}
	for _, p := range extraBlocked {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

func guardControl(_ string, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || IsBlocked(ip) {
		return ErrBlockedAddress
	}
	return nil
}

// NewClient returns an HTTP client that can only reach public addresses.
func NewClient() *http.Client {
	dialer := &net.Dialer{Timeout: 10 * time.Second, Control: guardControl}
	transport := &http.Transport{
		Proxy:                  nil, // never route through an env-configured proxy
		DialContext:            dialer.DialContext,
		TLSHandshakeTimeout:    10 * time.Second,
		ResponseHeaderTimeout:  15 * time.Second,
		MaxResponseHeaderBytes: 64 << 10,
		ForceAttemptHTTP2:      true,
	}
	return &http.Client{
		Transport: transport,
		Timeout:   30 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxRedirects {
				return fmt.Errorf("stopped after %d redirects", maxRedirects)
			}
			return checkScheme(req.URL)
		},
	}
}

func checkScheme(u *nurl.URL) error {
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("unsupported URL scheme %q", u.Scheme)
	}
	if u.User != nil {
		return errors.New("URLs with credentials are not allowed")
	}
	return nil
}

type Fetcher struct{ Client *http.Client }

func New() *Fetcher { return &Fetcher{Client: NewClient()} }

// Fetch downloads rawURL and extracts readable text. Failures are reported
// in Response.Error so callers can relay them to the model.
func (f *Fetcher) Fetch(ctx context.Context, rawURL string) Response {
	u, err := nurl.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" {
		return Response{Error: "invalid URL"}
	}
	if err := checkScheme(u); err != nil {
		return Response{Error: err.Error()}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return Response{Error: err.Error()}
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,text/plain;q=0.9,*/*;q=0.5")
	resp, err := f.Client.Do(req)
	if err != nil {
		if errors.Is(err, ErrBlockedAddress) {
			return Response{Error: ErrBlockedAddress.Error()}
		}
		return Response{Error: "fetch failed: " + err.Error()}
	}
	defer resp.Body.Close()

	out := Response{FinalURL: resp.Request.URL.String(), Status: resp.StatusCode}
	ct := resp.Header.Get("Content-Type")
	mediaType, _, _ := mime.ParseMediaType(ct)
	out.ContentType = mediaType
	if resp.StatusCode >= 400 {
		out.Error = fmt.Sprintf("HTTP %d", resp.StatusCode)
		return out
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		out.Error = "read body: " + err.Error()
		return out
	}
	// Convert to UTF-8 using the declared or sniffed charset.
	var body io.Reader = bytes.NewReader(raw)
	if r, err := charset.NewReader(bytes.NewReader(raw), ct); err == nil {
		body = r
	}
	switch {
	case mediaType == "text/html" || mediaType == "application/xhtml+xml" || mediaType == "":
		article, err := readability.FromReader(body, resp.Request.URL)
		if err != nil {
			out.Error = "could not extract text: " + err.Error()
			return out
		}
		var sb strings.Builder
		if article.Node != nil {
			_ = article.RenderText(&sb)
		}
		out.Title, out.Byline, out.SiteName = article.Title(), article.Byline(), article.SiteName()
		if t, err := article.PublishedTime(); err == nil && !t.IsZero() {
			out.Published = t.Format(time.DateOnly)
		}
		out.Text = tidy(sb.String())
	case strings.HasPrefix(mediaType, "text/") || mediaType == "application/json":
		b, err := io.ReadAll(body)
		if err != nil {
			out.Error = err.Error()
			return out
		}
		out.Text = tidy(string(b))
	default:
		out.Error = fmt.Sprintf("unsupported content type %q", mediaType)
		return out
	}
	if out.Title == "" {
		out.Title = u.Host
	}
	if out.Text == "" {
		out.Error = "page has no readable text"
	}
	return out
}

// MaxDownloadBytes caps raw file downloads (PDFs, spreadsheets…).
const MaxDownloadBytes = 25 << 20

// Download is a raw file fetched for an agent's sandbox.
type Download struct {
	FinalURL    string
	ContentType string
	Filename    string // from Content-Disposition or the URL path
	Data        []byte
}

// Download fetches rawURL as-is, with the same address guard as Fetch.
func (f *Fetcher) Download(ctx context.Context, rawURL string) (Download, error) {
	u, err := nurl.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" {
		return Download{}, errors.New("invalid URL")
	}
	if err := checkScheme(u); err != nil {
		return Download{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return Download{}, err
	}
	req.Header.Set("User-Agent", userAgent)
	client := *f.Client
	client.Timeout = 2 * time.Minute
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, ErrBlockedAddress) {
			return Download{}, ErrBlockedAddress
		}
		return Download{}, fmt.Errorf("download failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return Download{}, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxDownloadBytes+1))
	if err != nil {
		return Download{}, fmt.Errorf("read body: %w", err)
	}
	if len(data) > MaxDownloadBytes {
		return Download{}, fmt.Errorf("file is larger than %d MB", MaxDownloadBytes>>20)
	}
	d := Download{FinalURL: resp.Request.URL.String(), Data: data}
	d.ContentType, _, _ = mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if _, params, err := mime.ParseMediaType(resp.Header.Get("Content-Disposition")); err == nil {
		d.Filename = params["filename"]
	}
	if d.Filename == "" {
		d.Filename = pathBase(resp.Request.URL.Path)
	}
	return d, nil
}

func pathBase(p string) string {
	if i := strings.LastIndex(p, "/"); i >= 0 {
		p = p[i+1:]
	}
	if q, err := nurl.PathUnescape(p); err == nil {
		p = q
	}
	return p
}

var blankLines = regexp.MustCompile(`\n[ \t]*\n(?:[ \t]*\n)+`)

func tidy(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.TrimSpace(blankLines.ReplaceAllString(s, "\n\n"))
}
