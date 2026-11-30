package run

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func watchRunResponse(req *http.Request, status string) *http.Response {
	number := strings.TrimPrefix(req.URL.Path, "/api/v8/repos/team/demo/actions/runs/")
	body := fmt.Sprintf(`{
		"workflow_run_id": %q,
		"workflow_name": "CI",
		"head_branch": "main",
		"status": %q
	}`, number, status)
	return runResponse(req, http.StatusOK, body)
}

func TestRunWatchTracksStatusUntilTerminal(t *testing.T) {
	statuses := []string{"RUNNING", "COMPLETED"}
	calls := 0
	transport := runRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodGet || req.URL.Path != "/api/v8/repos/team/demo/actions/runs/run-1" {
			t.Fatalf("request = %s %s", req.Method, req.URL.Path)
		}
		status := statuses[min(calls, len(statuses)-1)]
		calls++
		return watchRunResponse(req, status), nil
	})
	factory := runFactory(runTestConfig{token: "secret"}, transport)
	client, err := newActionsClient(factory, "secret")
	if err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	err = watchRun(context.Background(), &out, factory, watchOptions{Interval: time.Millisecond, ExitStatus: true}, client, "team", "demo", "run-1")
	if err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("calls = %d, want 2", calls)
	}

	output := out.String()
	for _, want := range []string{
		"Run: run-1",
		"Workflow: CI",
		"Branch: main",
		"URL: https://atomgit.com/team/demo/actions/runs/run-1",
		"Status: RUNNING",
		"Status: COMPLETED",
		"Run run-1 finished with status COMPLETED.",
	} {
		if !strings.Contains(output, want) {
			t.Fatalf("output missing %q:\n%s", want, output)
		}
	}
}

func TestRunWatchExitStatusFailsOnFailure(t *testing.T) {
	transport := runRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		return watchRunResponse(req, "FAILED"), nil
	})
	factory := runFactory(runTestConfig{token: "secret"}, transport)
	client, err := newActionsClient(factory, "secret")
	if err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	err = watchRun(context.Background(), &out, factory, watchOptions{Interval: time.Millisecond, ExitStatus: true}, client, "team", "demo", "run-2")
	if err == nil || !strings.Contains(err.Error(), "finished with status FAILED") {
		t.Fatalf("error = %v, want failure status", err)
	}
	if !strings.Contains(out.String(), "Run run-2 finished with status FAILED.") {
		t.Fatalf("output = %s", out.String())
	}
}

func TestRunWatchWithoutExitStatusSucceedsOnFailure(t *testing.T) {
	transport := runRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		return watchRunResponse(req, "FAILED"), nil
	})
	factory := runFactory(runTestConfig{token: "secret"}, transport)
	client, err := newActionsClient(factory, "secret")
	if err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := watchRun(context.Background(), &out, factory, watchOptions{Interval: time.Millisecond}, client, "team", "demo", "run-3"); err != nil {
		t.Fatal(err)
	}
}

func TestRunWatchStopsOnContextCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	transport := runRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		cancel()
		return watchRunResponse(req, "RUNNING"), nil
	})
	factory := runFactory(runTestConfig{token: "secret"}, transport)
	client, err := newActionsClient(factory, "secret")
	if err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	err = watchRun(ctx, &out, factory, watchOptions{Interval: time.Hour}, client, "team", "demo", "run-4")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
}

func TestRunWatchCommandRejectsShortInterval(t *testing.T) {
	requests := 0
	factory := runFactory(runTestConfig{token: "secret"}, func(req *http.Request) (*http.Response, error) {
		requests++
		return watchRunResponse(req, "COMPLETED"), nil
	})
	cmd := newCmdRunWatch(factory)
	if err := cmd.Flags().Set("interval", "500ms"); err != nil {
		t.Fatal(err)
	}
	cmd.SetOut(&bytes.Buffer{})
	err := cmd.RunE(cmd, []string{"team/demo", "run-5"})
	if err == nil || !strings.Contains(err.Error(), "invalid interval") {
		t.Fatalf("error = %v, want invalid interval", err)
	}
	if requests != 0 {
		t.Fatalf("requests = %d, want 0", requests)
	}
}

func TestRunWatchReportsFetchError(t *testing.T) {
	transport := runRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		return runResponse(req, http.StatusInternalServerError, `{"message":"boom"}`), nil
	})
	factory := runFactory(runTestConfig{token: "secret"}, transport)
	client, err := newActionsClient(factory, "secret")
	if err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	err = watchRun(context.Background(), &out, factory, watchOptions{Interval: time.Millisecond}, client, "team", "demo", "run-6")
	if err == nil || !strings.Contains(err.Error(), "watch workflow run run-6") {
		t.Fatalf("error = %v, want run context", err)
	}
}
