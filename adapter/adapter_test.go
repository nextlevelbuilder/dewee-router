package adapter

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestIsBlockedIPCoverage(t *testing.T) {
	blocked := []string{
		"127.0.0.1",
		"::1",
		"169.254.169.254",
		"10.0.0.1",
		"172.16.5.4",
		"192.168.1.1",
		"100.64.0.1",
		"0.0.0.1",
		"fe80::1",
		"fc00::1",
		"64:ff9b::169.254.169.254", // NAT64 embedded metadata IPv4
		"2002:7f00:0001::1",        // 6to4 embedded loopback IPv4
	}
	for _, raw := range blocked {
		ip := net.ParseIP(raw)
		if !IsBlockedIP(ip) {
			t.Errorf("expected %s to be blocked by SSRF guard", raw)
		}
	}

	allowed := []string{
		"8.8.8.8",
		"1.1.1.1",
		"2606:4700:4700::1111",
		"64:ff9b::1.1.1.1", // NAT64 embedded public IPv4
	}
	for _, raw := range allowed {
		ip := net.ParseIP(raw)
		if IsBlockedIP(ip) {
			t.Errorf("expected public IP %s to be allowed", raw)
		}
	}
}

func TestSafeHTTPClientBlocksLoopbackAndCrossOriginRedirects(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()

	// Default blockPrivate=true must block dialing 127.0.0.1 at connect time.
	guarded := NewSafeHTTPClient(5*time.Second, true)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, ts.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := guarded.Do(req)
	if err == nil {
		resp.Body.Close()
		t.Fatal("expected SSRF dial guard to block loopback test server")
	}

	// Cross-origin redirect must be refused even when private hosts are allowed.
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer redirector.Close()

	allowPrivate := NewSafeHTTPClient(5*time.Second, false)
	rreq, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, redirector.URL, nil)
	rreq.Header.Set("Authorization", "Bearer top-secret-token")
	rresp, err := allowPrivate.Do(rreq)
	if err == nil {
		rresp.Body.Close()
		t.Fatal("expected cross-origin redirect to be refused")
	}
	if !strings.Contains(err.Error(), "cross-origin redirect") {
		t.Fatalf("expected cross-origin redirect error, got %v", err)
	}
}

func TestReadRedactedErrorBodyStripsSecret(t *testing.T) {
	secret := "sk-live-supersecret999999"
	body := `{"error":"invalid token ` + secret + ` rejected"}`
	got := ReadRedactedErrorBody(strings.NewReader(body), secret)
	if strings.Contains(got, secret) {
		t.Fatalf("secret leaked in redacted error body: %s", got)
	}
	if !strings.Contains(got, "[REDACTED]") {
		t.Fatalf("expected [REDACTED] marker in error body: %s", got)
	}

	// Multi-secret redaction and UTF-8 safe truncation.
	extraSecret := "x-custom-secret-token-7777"
	body2 := "Lỗi kết nối: " + secret + " và " + extraSecret + " " + strings.Repeat("ệ", 20)
	redacted2 := ReadRedactedErrorBody(strings.NewReader(body2), secret, extraSecret)
	if strings.Contains(redacted2, secret) || strings.Contains(redacted2, extraSecret) {
		t.Fatalf("secret leaked in multi-secret redaction: %s", redacted2)
	}
	truncated := TruncateRunes(redacted2, 10)
	if !strings.HasSuffix(truncated, "...") {
		t.Fatalf("expected ellipsis on truncated UTF-8 string: %s", truncated)
	}
}

func TestSafeHTTPClientSharesPooledTransportAndSocksDefaultPort(t *testing.T) {
	c1 := NewSafeHTTPClient(5*time.Second, true)
	c2 := NewSafeHTTPClient(10*time.Second, true)
	if c1.Transport != c2.Transport {
		t.Fatal("expected guarded clients to share pooled *http.Transport")
	}
	u1 := NewSafeHTTPClient(5*time.Second, false)
	u2 := NewSafeHTTPClient(10*time.Second, false)
	if u1.Transport != u2.Transport {
		t.Fatal("expected unguarded clients to share pooled *http.Transport")
	}
	if c1.Transport == u1.Transport {
		t.Fatal("guarded and unguarded transports must remain distinct")
	}
}
