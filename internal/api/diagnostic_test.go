package api

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

type diagnosticRoundTripFunc func(*http.Request) (*http.Response, error)

func (f diagnosticRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestDiagnosticRequestAllowlist(t *testing.T) {
	var out bytes.Buffer
	ctx := WithDiagnostics(context.Background(), NewDiagnostics(&out))
	raw := "https://private-user:private-password@private-host/api/v5/repos/private-owner/private-repo?access_token=private-query&code=private-oauth&page=2&per_page=100"
	req, _ := http.NewRequestWithContext(ctx, "GET", raw, strings.NewReader("private-body"))
	req.Header.Set("Authorization", "Bearer private-token")
	req.Header.Set("Cookie", "session=private-cookie")
	transport := diagnosticTransport{base: diagnosticRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r != req {
			t.Fatal("request changed")
		}
		return &http.Response{StatusCode: 401, Header: http.Header{"X-Request-Id": []string{"private-header\x1b[31m"}}, Body: io.NopCloser(strings.NewReader("private-response"))}, nil
	})}
	resp, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(resp.Body)
	if string(got) != "private-response" {
		t.Fatalf("body=%q", got)
	}
	_ = resp.Body.Close()
	for _, s := range []string{"private-", "Authorization", "Cookie", "\x1b"} {
		if strings.Contains(out.String(), s) {
			t.Fatalf("leaked %q: %s", s, out.String())
		}
	}
	for _, s := range []string{`"api":"v5"`, `"status":401`, `"event":"pagination"`, `"page":2`, `"request_id_sha256":`, `"event":"response"`} {
		if !strings.Contains(out.String(), s) {
			t.Fatalf("missing %q: %s", s, out.String())
		}
	}
}

func TestDiagnosticBounds(t *testing.T) {
	var out bytes.Buffer
	d := NewDiagnostics(&out)
	for range 1000 {
		d.Record(DiagnosticEvent{Event: "http", Path: strings.Repeat("x", 500)})
	}
	if out.Len() > DiagnosticMaxBytes || strings.Count(out.String(), "\n") > DiagnosticMaxEvents {
		t.Fatalf("unbounded: %d", out.Len())
	}
	if strings.Count(out.String(), `"event":"truncated"`) != 1 {
		t.Fatalf("missing limit marker")
	}
}

func TestDiagnosticBodyCancellationAndFailure(t *testing.T) {
	for _, cause := range []error{context.Canceled, context.DeadlineExceeded, errors.New("private-error")} {
		var out bytes.Buffer
		ctx := WithDiagnostics(context.Background(), NewDiagnostics(&out))
		b := &diagnosticBody{ReadCloser: diagnosticFailedBody{cause}, ctx: ctx}
		_, err := b.Read(make([]byte, 1))
		if !errors.Is(err, cause) {
			t.Fatalf("error changed: %v", err)
		}
		_ = b.Close()
		if strings.Contains(out.String(), "private-error") || strings.Count(out.String(), `"event":"response"`) != 1 {
			t.Fatalf("events=%s", out.String())
		}
	}
}

type diagnosticFailedBody struct{ err error }

func (b diagnosticFailedBody) Read([]byte) (int, error) { return 0, b.err }
func (b diagnosticFailedBody) Close() error             { return nil }

func TestDiagnosticEndpointNeverPrintsEncodedSecrets(t *testing.T) {
	for _, raw := range []string{"https://user:password@api.atomgit.com/api/v5/repos/owner/a%2Fb?code=secret", "https://secret-host/secret/file", "https://api.atomgit.com/api/v8/repos/owner/repo/actions/runs"} {
		u, _ := url.Parse(raw)
		host, api, path := diagnosticEndpoint(u)
		for _, s := range []string{"password", "user:", "owner", "a%2Fb", "secret", "actions", "runs"} {
			if strings.Contains(host+api+path, s) {
				t.Fatalf("leaked %s: %s %s %s", s, host, api, path)
			}
		}
	}
}

func TestDiagnosticsRedirectCredentialBoundary(t *testing.T) {
	var trace bytes.Buffer
	ctx := WithDiagnostics(context.Background(), NewDiagnostics(&trace))
	calls := 0
	client := &http.Client{Transport: diagnosticRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		if calls == 1 {
			if r.Header.Get("Authorization") != "Bearer private-token" {
				t.Fatal("initial authentication changed")
			}
		} else if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.URL.User != nil {
			t.Fatal("credentials restored after cross-origin redirect")
		}
		resp := &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("ok")), Request: r}
		if calls <= 2 {
			resp.StatusCode = 302
			location := "https://other.test/private-path?code=private-code"
			if calls == 2 {
				location = "https://api.atomgit.com/api/v5/user"
			}
			resp.Header.Set("Location", location)
		}
		return resp, nil
	})}
	// api's generic request command already applies this wrapper; the base
	// client wraps it again. Assert that this produces one event per hop.
	client = RedirectSafeHTTPClient(RedirectSafeHTTPClient(client))
	req, _ := http.NewRequestWithContext(ctx, "GET", "https://api.atomgit.com/api/v5/user", nil)
	req.Header.Set("Authorization", "Bearer private-token")
	req.Header.Set("Cookie", "private-cookie")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if calls != 3 || strings.Count(trace.String(), `"event":"http"`) != 3 || strings.Count(trace.String(), `"event":"redirect"`) != 2 {
		t.Fatalf("calls=%d trace=%s", calls, trace.String())
	}
	for _, s := range []string{"private-", "Bearer", "other.test"} {
		if strings.Contains(trace.String(), s) {
			t.Fatalf("leaked %q: %s", s, trace.String())
		}
	}
}

func TestDiagnosticsDoNotChangeRetryPolicy(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		var trace bytes.Buffer
		ctx := context.Background()
		if enabled {
			ctx = WithDiagnostics(ctx, NewDiagnostics(&trace))
		}
		calls := 0
		c := NewClientWithBaseURL("private-token", "https://api.atomgit.com/api/v5", &http.Client{Transport: diagnosticRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			calls++
			status := 200
			if calls == 1 {
				status = 429
			}
			return &http.Response{StatusCode: status, Header: http.Header{"Retry-After": []string{"0"}}, Body: io.NopCloser(strings.NewReader(`{}`)), Request: r}, nil
		})}).WithContext(ctx)
		c.rateLimitPolicy.wait = func(context.Context, time.Duration) error { return nil }
		if err := c.Get("/repos/private-owner/private-repo?page=1&per_page=100", &map[string]any{}); err != nil {
			t.Fatal(err)
		}
		if calls != 2 {
			t.Fatalf("diagnostics=%v calls=%d", enabled, calls)
		}
		if enabled && !strings.Contains(trace.String(), `"event":"retry"`) {
			t.Fatalf("missing retry: %s", trace.String())
		}
		if !enabled && trace.Len() != 0 {
			t.Fatal("diagnostics enabled by default")
		}
	}
}

func TestDiagnosticsFailedWriterDoesNotChangeHTTPResult(t *testing.T) {
	ctx := WithDiagnostics(context.Background(), NewDiagnostics(diagnosticBrokenWriter{}))
	req, _ := http.NewRequestWithContext(ctx, "GET", "https://api.atomgit.com/api/v5/user", nil)
	c := RedirectSafeHTTPClient(&http.Client{Transport: diagnosticRoundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("ok")), Request: r}, nil
	})})
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil || string(body) != "ok" {
		t.Fatalf("body=%q err=%v", body, err)
	}
}

type diagnosticBrokenWriter struct{}

func (diagnosticBrokenWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestDiagnosticSanitizationKeepsJSONValid(t *testing.T) {
	var out bytes.Buffer
	NewDiagnostics(&out).Record(DiagnosticEvent{Event: "start", Version: "v1\x7f\x1b[31m\u202e Bearer private-token"})
	data := strings.TrimPrefix(strings.TrimSpace(out.String()), "[diagnose] ")
	if !json.Valid([]byte(data)) {
		t.Fatalf("invalid JSON: %q", data)
	}
	for _, s := range []string{"\x7f", "\x1b", "\u202e", "private-token"} {
		if strings.Contains(out.String(), s) {
			t.Fatalf("unsafe %q: %q", s, out.String())
		}
	}
}

func TestDiagnosticConcurrentLimit(t *testing.T) {
	var out bytes.Buffer
	d := NewDiagnostics(&out)
	var wg sync.WaitGroup
	for range 200 {
		wg.Go(func() { d.Record(DiagnosticEvent{Event: "http"}) })
	}
	wg.Wait()
	if out.Len() > DiagnosticMaxBytes || strings.Count(out.String(), "\n") > DiagnosticMaxEvents {
		t.Fatalf("bounds exceeded: %d", out.Len())
	}
}

func TestDiagnosticTransportErrorsExposeOnlyClassification(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{context.Canceled, "canceled"},
		{context.DeadlineExceeded, "timeout"},
		{&net.DNSError{Name: "private-host", Err: "private-detail"}, "dns-error"},
		{&net.OpError{Op: "proxyconnect", Err: errors.New("private-proxy")}, "proxy-error"},
		{&tls.CertificateVerificationError{Err: errors.New("private-certificate")}, "tls-error"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			var out bytes.Buffer
			ctx := WithDiagnostics(context.Background(), NewDiagnostics(&out))
			req, _ := http.NewRequestWithContext(ctx, "GET", "https://api.atomgit.com/api/v5/user", nil)
			transport := diagnosticTransport{base: diagnosticRoundTripFunc(func(*http.Request) (*http.Response, error) { return nil, tc.err })}
			resp, err := transport.RoundTrip(req)
			if resp != nil {
				_ = resp.Body.Close()
			}
			if !errors.Is(err, tc.err) || !strings.Contains(out.String(), `"outcome":"`+tc.want+`"`) || strings.Contains(out.String(), "private-") {
				t.Fatalf("error=%v diagnostic=%s", err, out.String())
			}
		})
	}
}
