package root

import (
	"bytes"
	"io"
	"net/http"
	"strings"
	"testing"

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
		HttpClient: func() (*http.Client, error) {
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
