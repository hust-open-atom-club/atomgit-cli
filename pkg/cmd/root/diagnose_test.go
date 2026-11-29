package root

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"atomgit.com/hust-open-atom-club/atomgit-cli/internal/api"
	"atomgit.com/hust-open-atom-club/atomgit-cli/pkg/cmdutil"
	"github.com/spf13/cobra"
)

func TestDiagnosePreservesInvocation(t *testing.T) {
	sentinel := errors.New("target failed")
	for _, targetErr := range []error{nil, sentinel} {
		for _, raw := range []bool{false, true} {
			var out, diagnostic bytes.Buffer
			root, err := newCmdRootWithWriters(&cmdutil.Factory{}, &out, &diagnostic)
			if err != nil {
				t.Fatal(err)
			}
			runs, hooks, posts := 0, 0, 0
			root.PersistentPostRunE = func(*cobra.Command, []string) error { posts++; return nil }
			original := root.PersistentPreRunE
			root.PersistentPreRunE = func(c *cobra.Command, args []string) error {
				hooks++
				return original(c, args)
			}
			root.AddCommand(&cobra.Command{Use: "fixture", RunE: func(c *cobra.Command, args []string) error {
				runs++
				if _, ok := c.Context().Deadline(); ok {
					t.Fatal("diagnose installed a timeout")
				}
				if len(args) != 1 || args[0] != "private-argument" {
					t.Fatalf("args=%v", args)
				}
				input, _ := io.ReadAll(c.InOrStdin())
				if string(input) != "yes\n" {
					t.Fatalf("stdin=%q", input)
				}
				_, _ = c.OutOrStdout().Write([]byte("payload\x1b[31m\n"))
				return targetErr
			}})
			root.SetIn(strings.NewReader("yes\n"))
			args := []string{"diagnose", "--", "fixture", "private-argument"}
			if raw {
				args = append([]string{"--raw-output"}, args...)
			}
			root.SetArgs(args)
			err = root.ExecuteContext(context.Background())
			if !errors.Is(err, targetErr) {
				t.Fatalf("error=%v want %v", err, targetErr)
			}
			wantPosts := 0
			if targetErr == nil {
				wantPosts = 1
			}
			if posts != wantPosts {
				t.Fatalf("post hooks=%d want %d", posts, wantPosts)
			}
			if runs != 1 || hooks != 1 {
				t.Fatalf("runs=%d hooks=%d", runs, hooks)
			}
			_ = cmdutil.FlushWriter(root.OutOrStdout())
			want := "payload\\x1b[31m\n"
			if raw {
				want = "payload\x1b[31m\n"
			}
			if out.String() != want {
				t.Fatalf("stdout=%q want %q", out.String(), want)
			}
			if strings.Contains(diagnostic.String(), "private-argument") || !strings.Contains(diagnostic.String(), `"event":"finish"`) {
				t.Fatalf("diagnostic=%q", diagnostic.String())
			}
		}
	}
}

func TestDiagnoseJSONMatchesDirectCommand(t *testing.T) {
	var outputs []string
	for _, prefix := range [][]string{nil, {"diagnose", "--"}} {
		var out, diagnostic bytes.Buffer
		cmd, err := newCmdRootWithWriters(&cmdutil.Factory{}, &out, &diagnostic)
		if err != nil {
			t.Fatal(err)
		}
		cmd.SetArgs(append(prefix, "version", "--json"))
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
		_ = cmdutil.FlushWriter(cmd.OutOrStdout())
		outputs = append(outputs, out.String())
	}
	if outputs[0] != outputs[1] {
		t.Fatalf("stdout changed: %q / %q", outputs[0], outputs[1])
	}
}

func TestDiagnoseRejectsMissingSeparatorAndNesting(t *testing.T) {
	for _, args := range [][]string{{"diagnose"}, {"diagnose", "version"}, {"diagnose", "--"}, {"diagnose", "--", "diagnose", "--", "version"}} {
		cmd, err := newCmdRootWithWriters(&cmdutil.Factory{}, io.Discard, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		cmd.SetArgs(args)
		if err := cmd.Execute(); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
}

func TestDiagnoseHTTPAndRepositoryEvents(t *testing.T) {
	for _, args := range [][]string{
		{"repo", "view", "owner/repo", "--json"},
		{"api", "/repos/owner/repo?access_token=private-query&code=private-code"},
		{"run", "list", "owner/repo", "--json"},
	} {
		t.Run(strings.Join(args[:2], "-"), func(t *testing.T) {
			requests := 0
			f := &cmdutil.Factory{Config: rootTestConfig{}, HTTPClient: func() (*http.Client, error) {
				return &http.Client{Transport: rootRoundTripFunc(func(r *http.Request) (*http.Response, error) {
					requests++
					body := `{"name":"repo","full_name":"owner/repo","owner":{"login":"owner"}}`
					if strings.Contains(r.URL.Path, "/api/v8/") {
						body = `{"total_count":0,"workflow_runs":[]}`
					}
					return &http.Response{StatusCode: 200, Header: http.Header{"X-Request-Id": []string{"Bearer private-response"}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
				})}, nil
			}}
			var out, diagnostic bytes.Buffer
			cmd, err := newCmdRootWithWriters(f, &out, &diagnostic)
			if err != nil {
				t.Fatal(err)
			}
			cmd.SetArgs(append([]string{"diagnose", "--", "--raw-output"}, args...))
			if err := cmd.Execute(); err != nil {
				t.Fatal(err)
			}
			if requests != 1 {
				t.Fatalf("requests=%d", requests)
			}
			text := diagnostic.String()
			if !strings.Contains(text, `"event":"http"`) || !strings.Contains(text, `"status":200`) {
				t.Fatalf("missing request: %s", text)
			}
			for _, secret := range []string{"owner/repo", "private-query", "private-code", "private-response", "Bearer", "secret"} {
				if strings.Contains(text, secret) {
					t.Fatalf("leaked %q: %s", secret, text)
				}
			}
			if args[0] != "api" && !strings.Contains(text, `"source":"explicit"`) {
				t.Fatalf("missing repository decision: %s", text)
			}
		})
	}
}

func TestDiagnosePropagatesCancellation(t *testing.T) {
	var out, diagnostic bytes.Buffer
	started := make(chan struct{})
	f := &cmdutil.Factory{Config: rootTestConfig{}, HTTPClient: func() (*http.Client, error) {
		return &http.Client{Transport: rootRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			close(started)
			<-r.Context().Done()
			return nil, r.Context().Err()
		})}, nil
	}}
	cmd, err := newCmdRootWithWriters(f, &out, &diagnostic)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd.SetArgs([]string{"diagnose", "--", "repo", "view", "owner/repo", "--json"})
	done := make(chan error, 1)
	go func() { done <- cmd.ExecuteContext(ctx) }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("request not started")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error=%v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancellation ignored")
	}
	if out.Len() != 0 || !strings.Contains(diagnostic.String(), `"outcome":"canceled"`) {
		t.Fatalf("stdout=%q trace=%s", out.String(), diagnostic.String())
	}
}

func TestDiagnoseDoesNotReplayWrites(t *testing.T) {
	for _, status := range []int{200, 500} {
		var outputs []string
		for _, traced := range []bool{false, true} {
			requests := 0
			f := &cmdutil.Factory{Config: rootTestConfig{}, HTTPClient: func() (*http.Client, error) {
				return &http.Client{Transport: rootRoundTripFunc(func(r *http.Request) (*http.Response, error) {
					requests++
					if r.Method != "PUT" || r.URL.Path != "/api/v5/repos/owner/repo/repo_settings" {
						t.Fatalf("unexpected %s %s", r.Method, r.URL.Path)
					}
					body, _ := io.ReadAll(r.Body)
					if !strings.Contains(string(body), `"disable_fork":true`) {
						t.Fatalf("body=%q", body)
					}
					return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"disable_fork":true}`)), Request: r}, nil
				})}, nil
			}}
			var out, diagnostic bytes.Buffer
			cmd, err := newCmdRootWithWriters(f, &out, &diagnostic)
			if err != nil {
				t.Fatal(err)
			}
			args := []string{"repo", "settings", "edit", "owner/repo", "--disable-fork", "--yes", "--json"}
			if traced {
				args = append([]string{"diagnose", "--"}, args...)
			}
			cmd.SetArgs(args)
			err = cmd.Execute()
			if (err == nil) != (status == 200) || requests != 1 {
				t.Fatalf("status=%d traced=%v requests=%d err=%v", status, traced, requests, err)
			}
			_ = cmdutil.FlushWriter(cmd.OutOrStdout())
			outputs = append(outputs, out.String())
		}
		if outputs[0] != outputs[1] {
			t.Fatalf("write stdout changed: %v", outputs)
		}
	}
}

func TestDiagnosticWriterFailureDoesNotPoisonRootFlush(t *testing.T) {
	var out bytes.Buffer
	cmd, err := newCmdRootWithWriters(&cmdutil.Factory{}, &out, diagnosticErrorWriter{})
	if err != nil {
		t.Fatal(err)
	}
	cmd.SetArgs([]string{"diagnose", "--", "version", "--json"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if err := cmdutil.FlushWriter(cmd.ErrOrStderr()); err != nil {
		t.Fatalf("optional diagnostic poisoned stderr: %v", err)
	}
}

type diagnosticErrorWriter struct{}

func (diagnosticErrorWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestDiagnoseDoesNotLeakContextIntoLaterInvocation(t *testing.T) {
	var out, trace bytes.Buffer
	cmd, err := newCmdRootWithWriters(&cmdutil.Factory{}, &out, &trace)
	if err != nil {
		t.Fatal(err)
	}
	cmd.AddCommand(&cobra.Command{Use: "fixture", RunE: func(c *cobra.Command, _ []string) error {
		api.EmitDiagnostic(c.Context(), api.DiagnosticEvent{Event: "fixture"})
		return nil
	}})
	cmd.SetArgs([]string{"diagnose", "--", "fixture"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	before := trace.Len()
	cmd.SetArgs([]string{"fixture"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	if trace.Len() != before {
		t.Fatal("tracing leaked into an ordinary invocation")
	}
}
