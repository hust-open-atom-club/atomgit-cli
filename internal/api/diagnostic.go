package api

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	DiagnosticMaxEvents     = 128
	DiagnosticMaxBytes      = 64 * 1024
	diagnosticMaxEventBytes = 1024
)

// DiagnosticEvent is deliberately an allowlist, not arbitrary request data.
// Callers supply fixed event/source/outcome labels, never arguments or errors.
type DiagnosticEvent struct {
	Event      string `json:"event"`
	Version    string `json:"version,omitempty"`
	Platform   string `json:"platform,omitempty"`
	Source     string `json:"source,omitempty"`
	Outcome    string `json:"outcome,omitempty"`
	Method     string `json:"method,omitempty"`
	API        string `json:"api,omitempty"`
	Host       string `json:"host,omitempty"`
	Path       string `json:"path,omitempty"`
	Status     int    `json:"status,omitempty"`
	DurationMS int64  `json:"duration_ms"`
	RequestID  string `json:"request_id_sha256,omitempty"`
	Page       int    `json:"page,omitempty"`
	PerPage    int    `json:"per_page,omitempty"`
	Attempt    int    `json:"attempt,omitempty"`
	DelayMS    int64  `json:"delay_ms,omitempty"`
}

type diagnosticKey struct{}

// Diagnostics is an optional, best-effort sink. A broken diagnostic writer
// must not turn an acknowledged write or a successful command into failure.
type Diagnostics struct {
	mu            sync.Mutex
	writer        io.Writer
	events, bytes int
	stopped       bool
}

func NewDiagnostics(w io.Writer) *Diagnostics { return &Diagnostics{writer: w} }
func WithDiagnostics(ctx context.Context, d *Diagnostics) context.Context {
	return context.WithValue(ctx, diagnosticKey{}, d)
}
func DiagnosticsEnabled(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	d, _ := ctx.Value(diagnosticKey{}).(*Diagnostics)
	return d != nil
}
func EmitDiagnostic(ctx context.Context, e DiagnosticEvent) {
	if ctx == nil {
		return
	}
	if d, _ := ctx.Value(diagnosticKey{}).(*Diagnostics); d != nil {
		d.Record(e)
	}
}

func (d *Diagnostics) Record(e DiagnosticEvent) {
	if d == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.stopped || d.writer == nil {
		return
	}
	// Sanitize values before JSON encoding: escaping an already encoded DEL
	// as \x7f would otherwise produce invalid JSON. This shared boundary is
	// always active, including --raw-output.
	for _, value := range []*string{&e.Event, &e.Version, &e.Platform, &e.Source, &e.Outcome, &e.Method, &e.API, &e.Host, &e.Path, &e.RequestID} {
		*value = SanitizeErrorText(*value)
	}
	data, _ := json.Marshal(e)
	line := "[diagnose] " + string(data) + "\n"
	const marker = "[diagnose] {\"event\":\"truncated\"}\n"
	if d.events >= DiagnosticMaxEvents-1 || len(line) > diagnosticMaxEventBytes || d.bytes+len(line)+len(marker) > DiagnosticMaxBytes {
		d.write([]byte(marker))
		d.stopped = true
		return
	}
	d.events++
	d.bytes += len(line)
	d.write([]byte(line))
}

func (d *Diagnostics) write(data []byte) {
	// Root writers have independent best-effort buffering for optional output.
	if w, ok := d.writer.(interface{ WriteBestEffort([]byte) }); ok {
		w.WriteBestEffort(data)
		return
	}
	if _, err := d.writer.Write(data); err != nil {
		d.stopped = true
	}
}

// diagnosticEndpoint never emits raw paths or query strings. Only the API
// prefix and top-level resource are retained; every remaining segment is a
// placeholder (including filenames, refs, IDs and user-supplied API paths).
func diagnosticEndpoint(u *url.URL) (host, apiVersion, path string) {
	if u == nil {
		return "", "", ""
	}
	switch strings.ToLower(u.Hostname()) {
	case "api.atomgit.com", "atomgit.com", "api.gitcode.com", "gitcode.com":
		host = strings.ToLower(u.Hostname())
	default:
		host = "<custom-host>"
	}
	parts := strings.Split(strings.Trim(u.EscapedPath(), "/"), "/")
	start := 0
	if len(parts) >= 2 && parts[0] == "api" && (parts[1] == "v5" || parts[1] == "v8") {
		apiVersion = parts[1]
		start = 2
	}
	if len(parts)-start > 16 {
		return host, apiVersion, "/<redacted-path>"
	}
	safe := make([]string, 0, len(parts)-start)
	for i, part := range parts[start:] {
		label := "{segment}"
		if i == 0 && apiVersion != "" {
			switch part {
			case "repos", "user", "users", "orgs", "search", "notifications", "enterprises":
				label = part
			}
		}
		safe = append(safe, label)
	}
	return host, apiVersion, "/" + strings.Join(safe, "/")
}

func diagnosticRequest(req *http.Request, event string) DiagnosticEvent {
	host, apiVersion, path := diagnosticEndpoint(req.URL)
	method := "OTHER"
	switch req.Method {
	case "GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS":
		method = req.Method
	}
	return DiagnosticEvent{Event: event, Host: host, API: apiVersion, Path: path, Method: method}
}

func diagnosticOutcome(err error) string {
	if err == nil {
		return "success"
	}
	if errors.Is(err, context.Canceled) {
		return "canceled"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "timeout"
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return "timeout"
	}
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return "dns-error"
	}
	var op *net.OpError
	if errors.As(err, &op) && op.Op == "proxyconnect" {
		return "proxy-error"
	}
	var certificate *tls.CertificateVerificationError
	if errors.As(err, &certificate) {
		return "tls-error"
	}
	return "failed"
}

type diagnosticTransport struct{ base http.RoundTripper }

func (t diagnosticTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if !DiagnosticsEnabled(req.Context()) {
		return t.base.RoundTrip(req)
	}
	EmitDiagnostic(req.Context(), diagnosticRequest(req, "request"))
	started := time.Now()
	resp, err := t.base.RoundTrip(req)
	e := diagnosticRequest(req, "http")
	e.Outcome = diagnosticOutcome(err)
	e.DurationMS = time.Since(started).Milliseconds()
	if resp != nil {
		e.Status = resp.StatusCode
		if err == nil && resp.StatusCode >= http.StatusBadRequest {
			e.Outcome = "http-error"
		}
		// Response headers are untrusted and can echo secrets. Fingerprint IDs
		// instead of printing their raw values; useful for correlating trace events.
		for _, name := range []string{"X-Request-Id", "X-Correlation-Id", "Request-Id"} {
			if id := resp.Header.Get(name); id != "" {
				if len(id) <= 256 {
					sum := sha256.Sum256([]byte(id))
					e.RequestID = hex.EncodeToString(sum[:8])
				}
				break
			}
		}
	}
	EmitDiagnostic(req.Context(), e)
	if page, _ := strconv.Atoi(req.URL.Query().Get("page")); page > 0 {
		perPage, _ := strconv.Atoi(req.URL.Query().Get("per_page"))
		EmitDiagnostic(req.Context(), DiagnosticEvent{Event: "pagination", Page: page, PerPage: max(perPage, 0), Status: e.Status})
	}
	if resp != nil && resp.Body != nil {
		resp.Body = &diagnosticBody{ReadCloser: resp.Body, ctx: req.Context(), started: started}
	}
	return resp, err
}

type diagnosticBody struct {
	io.ReadCloser
	ctx     context.Context
	started time.Time
	once    sync.Once
}

func (b *diagnosticBody) finish(outcome string) {
	b.once.Do(func() {
		EmitDiagnostic(b.ctx, DiagnosticEvent{Event: "response", Outcome: outcome, DurationMS: time.Since(b.started).Milliseconds()})
	})
}
func (b *diagnosticBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err == io.EOF {
		b.finish("complete")
	} else if err != nil {
		b.finish(diagnosticOutcome(err))
	}
	return n, err
}
func (b *diagnosticBody) Close() error {
	err := b.ReadCloser.Close()
	if err == nil {
		b.finish("closed")
	} else {
		b.finish(diagnosticOutcome(err))
	}
	return err
}
