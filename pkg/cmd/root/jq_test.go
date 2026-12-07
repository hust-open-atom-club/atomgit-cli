package root

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"atomgit.com/hust-open-atom-club/atomgit-cli/pkg/cmdutil"
)

// TestNewCmdRootRegistersJQOnJSONCommands proves the tree walk reaches real
// commands. --jq must never appear on a command without --json.
func TestNewCmdRootRegistersJQOnJSONCommands(t *testing.T) {
	cmd, err := newCmdRootWithWriters(&cmdutil.Factory{}, io.Discard, io.Discard)
	if err != nil {
		t.Fatal(err)
	}

	withJQ := [][]string{
		{"pr", "list"},
		{"pr", "view"},
		{"issue", "list"},
		{"repo", "view"},
		{"release", "list"},
		{"run", "list"},
		{"search", "issues"},
		{"auth", "status"},
	}
	for _, path := range withJQ {
		found, _, findErr := cmd.Find(path)
		if findErr != nil {
			t.Fatalf("find %v: %v", path, findErr)
		}
		if found.Flags().Lookup("jq") == nil {
			t.Errorf("%v does not register --jq", path)
		}
	}

	withoutJQ := [][]string{
		{"repo", "clone"},
		{"browse"},
		{"api"},
	}
	for _, path := range withoutJQ {
		found, _, findErr := cmd.Find(path)
		if findErr != nil {
			t.Fatalf("find %v: %v", path, findErr)
		}
		if found.Flags().Lookup("jq") != nil {
			t.Errorf("%v registers --jq without --json", path)
		}
	}
}

func TestRootJQFiltersPRViewWithoutExplicitJSON(t *testing.T) {
	factory := &cmdutil.Factory{
		Config: rootTestConfig{},
		HTTPClient: func() (*http.Client, error) {
			return &http.Client{Transport: rootRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				body := "[]"
				switch req.URL.Path {
				case "/api/v5/repos/owner/repo/pulls/1":
					body = `{"id":1,"number":1,"state":"open","title":"Fix bug","user":{"login":"tester"},"head":{"ref":"feat"},"base":{"ref":"main"}}`
				case "/api/v5/repos/owner/repo/pulls/1/labels":
				default:
					t.Errorf("unexpected request path %q", req.URL.Path)
				}
				return &http.Response{
					StatusCode: http.StatusOK,
					Status:     "200 OK",
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(body)),
					Request:    req,
				}, nil
			})}, nil
		},
	}

	var stdout, stderr bytes.Buffer
	cmd, err := newCmdRootWithWriters(factory, &stdout, &stderr)
	if err != nil {
		t.Fatal(err)
	}
	cmd.SetArgs([]string{"pr", "view", "owner/repo", "1", "--jq", ".state"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("execute: %v (stderr %q)", err, stderr.String())
	}
	if err := cmdutil.FlushWriter(cmd.OutOrStdout()); err != nil {
		t.Fatal(err)
	}
	if got, want := stdout.String(), "open\n"; got != want {
		t.Fatalf("stdout = %q, want %q", got, want)
	}
}

func TestRootJQRejectsHumanReadableOutput(t *testing.T) {
	// pr diff writes raw bytes and has no --json flag, so --jq must fail at
	// flag parsing instead of silently filtering non-JSON text.
	cmd, err := newCmdRootWithWriters(&cmdutil.Factory{}, io.Discard, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	cmd.SetArgs([]string{"pr", "diff", "owner/repo", "1", "--jq", "."})
	err = cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "unknown flag: --jq") {
		t.Fatalf("error = %v, want unknown flag", err)
	}
}

// An invalid program must fail before the command runs, otherwise a local typo
// on a JSON write command could change remote state.
func TestRootInvalidJQDoesNotSendRequests(t *testing.T) {
	requests := 0
	factory := &cmdutil.Factory{
		Config: rootTestConfig{},
		HTTPClient: func() (*http.Client, error) {
			return &http.Client{Transport: rootRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				requests++
				return &http.Response{
					StatusCode: http.StatusInternalServerError,
					Status:     "500 Internal Server Error",
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(`{}`)),
					Request:    req,
				}, nil
			})}, nil
		},
	}

	var stdout, stderr bytes.Buffer
	cmd, err := newCmdRootWithWriters(factory, &stdout, &stderr)
	if err != nil {
		t.Fatal(err)
	}
	cmd.SetArgs([]string{"repo", "settings", "edit", "owner/repo", "--disable-fork", "--yes", "--jq", ".state |"})
	err = cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "invalid jq expression") {
		t.Fatalf("error = %v, want invalid jq expression", err)
	}
	if requests != 0 {
		t.Fatalf("invalid --jq sent %d request(s)", requests)
	}
	if stdout.Len() != 0 {
		t.Fatalf("stdout = %q, want none", stdout.String())
	}
}

// A late evaluation error must discard the results produced before it.
func TestRootJQLateErrorLeavesNoPartialOutput(t *testing.T) {
	var stdout, stderr bytes.Buffer
	cmd, err := newCmdRootWithWriters(&cmdutil.Factory{}, &stdout, &stderr)
	if err != nil {
		t.Fatal(err)
	}
	cmd.SetArgs([]string{"version", "--jq", `0, error("boom")`})
	if err := cmd.Execute(); err == nil {
		t.Fatal("expected evaluation error")
	}
	if got := stdout.String(); got != "" {
		t.Fatalf("partial output was written: %q", got)
	}
}

// An infinite jq program must stop when the command context is canceled.
func TestRootJQCancellationStopsEvaluation(t *testing.T) {
	var stdout, stderr bytes.Buffer
	cmd, err := newCmdRootWithWriters(&cmdutil.Factory{}, &stdout, &stderr)
	if err != nil {
		t.Fatal(err)
	}
	cmd.SetArgs([]string{"version", "--jq", "def loop: loop; loop"})

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	err = cmd.ExecuteContext(ctx)
	if err == nil {
		t.Fatal("expected evaluation to stop")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("cancellation took %v", elapsed)
	}
	if got := stdout.String(); got != "" {
		t.Fatalf("output = %q, want none", got)
	}
}

// auth status writes a complete report before it reports a failed check.
// --jq must keep the report and the non-zero exit status.
func TestRootJQKeepsAuthStatusReportOnFailure(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	var stdout, stderr bytes.Buffer
	cmd, err := newCmdRootWithWriters(&cmdutil.Factory{}, &stdout, &stderr)
	if err != nil {
		t.Fatal(err)
	}
	cmd.SetArgs([]string{"auth", "status", "--jq", ".localStatus"})
	if err := cmd.Execute(); err == nil {
		t.Fatal("auth status should fail without credentials")
	}
	if err := cmdutil.FlushWriter(cmd.OutOrStdout()); err != nil {
		t.Fatal(err)
	}
	if got, want := stdout.String(), "missing\n"; got != want {
		t.Fatalf("stdout = %q, want %q", got, want)
	}
}

// workflow validate writes the diagnostics before it reports an invalid
// workflow. --jq must keep the diagnostics and the non-zero exit status.
func TestRootJQKeepsWorkflowValidateReportOnFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "workflow.yml")
	if err := os.WriteFile(path, []byte("name: [\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	factory := &cmdutil.Factory{
		Config: rootTestConfig{},
		HTTPClient: func() (*http.Client, error) {
			return &http.Client{Transport: rootRoundTripFunc(func(req *http.Request) (*http.Response, error) {
				body := `{"valid":false,"diagnostics":[{"range":{"start":{"line":2,"column":1}},"severity":"Error","message":"expected node content"}]}`
				return &http.Response{
					StatusCode: http.StatusOK,
					Status:     "200 OK",
					Header:     make(http.Header),
					Body:       io.NopCloser(strings.NewReader(body)),
					Request:    req,
				}, nil
			})}, nil
		},
	}

	var stdout, stderr bytes.Buffer
	cmd, err := newCmdRootWithWriters(factory, &stdout, &stderr)
	if err != nil {
		t.Fatal(err)
	}
	cmd.SetArgs([]string{"workflow", "validate", "owner/repo", "--file", path, "--jq", ".diagnostics[].message"})
	err = cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "workflow is invalid") {
		t.Fatalf("error = %v, want workflow is invalid", err)
	}
	if err := cmdutil.FlushWriter(cmd.OutOrStdout()); err != nil {
		t.Fatal(err)
	}
	if got, want := stdout.String(), "expected node content\n"; got != want {
		t.Fatalf("stdout = %q, want %q", got, want)
	}
}
