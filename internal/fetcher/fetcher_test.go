package fetcher

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
)

func TestIsBlocked(t *testing.T) {
	blocked := []string{
		"127.0.0.1", "10.1.2.3", "172.16.0.1", "172.31.255.255", "192.168.1.10",
		"169.254.169.254", "0.0.0.0", "100.64.0.1", "224.0.0.1", "::1", "fe80::1",
		"fc00::1", "fd12:3456::1", "::ffff:192.168.1.1", "::ffff:127.0.0.1", "64:ff9b::a00:1",
	}
	for _, s := range blocked {
		if !IsBlocked(netip.MustParseAddr(s)) {
			t.Errorf("%s should be blocked", s)
		}
	}
	allowed := []string{"1.1.1.1", "8.8.8.8", "93.184.215.14", "2606:4700:4700::1111"}
	for _, s := range allowed {
		if IsBlocked(netip.MustParseAddr(s)) {
			t.Errorf("%s should be allowed", s)
		}
	}
}

func TestFetchRefusesLoopback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("secret"))
	}))
	defer srv.Close()

	resp := New().Fetch(context.Background(), srv.URL)
	if resp.Error != ErrBlockedAddress.Error() {
		t.Fatalf("expected blocked error, got %+v", resp)
	}
}

func TestFetchRefusesLocalhostName(t *testing.T) {
	resp := New().Fetch(context.Background(), "http://localhost:1/")
	if resp.Error != ErrBlockedAddress.Error() {
		t.Fatalf("expected blocked error, got %+v", resp)
	}
}

func TestFetchRejectsSchemes(t *testing.T) {
	for _, u := range []string{"file:///etc/passwd", "ftp://example.com/", "gopher://x", "http://user:pw@example.com/"} {
		resp := New().Fetch(context.Background(), u)
		if resp.Error == "" {
			t.Errorf("%s: expected error", u)
		}
	}
}

func TestTidy(t *testing.T) {
	got := tidy("a\r\n\r\n\r\n\r\nb\n \n\t\nc")
	if strings.Count(got, "\n\n\n") != 0 || !strings.Contains(got, "a\n\nb") {
		t.Fatalf("unexpected tidy output %q", got)
	}
}
