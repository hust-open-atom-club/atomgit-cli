package cmdutil

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
)

func filterForTest(t *testing.T, input, expression string) (string, error) {
	t.Helper()
	code, err := compileJQ(expression)
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	err = filterJSON(context.Background(), &buf, []byte(input), code)
	return buf.String(), err
}

func TestFilterJSON(t *testing.T) {
	tests := []struct {
		name       string
		expression string
		input      string
		want       string
	}{
		{
			name:       "field string is unquoted",
			expression: ".state",
			input:      `{"state":"open"}`,
			want:       "open\n",
		},
		{
			name:       "number",
			expression: ".count",
			input:      `{"count":3}`,
			want:       "3\n",
		},
		{
			name:       "boolean and null",
			expression: "[.merged, .milestone]",
			input:      `{"merged":false,"milestone":null}`,
			want:       "[false,null]\n",
		},
		{
			name:       "array iteration prints one value per line",
			expression: ".[].state",
			input:      `[{"state":"open"},{"state":"closed"}]`,
			want:       "open\nclosed\n",
		},
		{
			name:       "object result is compact JSON",
			expression: "{number, title}",
			input:      `{"number":"7","title":"Fix bug","state":"open"}`,
			want:       "{\"number\":\"7\",\"title\":\"Fix bug\"}\n",
		},
		{
			name:       "multiple input documents",
			expression: ".state",
			input:      "{\"state\":\"open\"}\n{\"state\":\"closed\"}\n",
			want:       "open\nclosed\n",
		},
		{
			name:       "large integer keeps all digits",
			expression: ".id",
			input:      `{"id":123456789012345678901234567890}`,
			want:       "123456789012345678901234567890\n",
		},
		{
			name:       "empty result prints nothing",
			expression: ".[]",
			input:      `[]`,
			want:       "",
		},
		{
			name:       "empty input prints nothing",
			expression: ".state",
			input:      "  \n",
			want:       "",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := filterForTest(t, tt.input, tt.expression)
			if err != nil {
				t.Fatalf("filterJSON() error = %v", err)
			}
			if got != tt.want {
				t.Fatalf("output = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestFilterJSONErrors(t *testing.T) {
	t.Run("syntax error", func(t *testing.T) {
		_, err := filterForTest(t, `{}`, ".state |")
		if err == nil || !strings.Contains(err.Error(), "invalid jq expression") {
			t.Fatalf("error = %v, want invalid jq expression", err)
		}
	})
	t.Run("undefined function", func(t *testing.T) {
		_, err := filterForTest(t, `{}`, "missing_function")
		if err == nil || !strings.Contains(err.Error(), "invalid jq expression") {
			t.Fatalf("error = %v, want compile error", err)
		}
	})
	t.Run("invalid JSON", func(t *testing.T) {
		_, err := filterForTest(t, "State: open\n", ".state")
		if err == nil || !strings.Contains(err.Error(), "needs JSON output") {
			t.Fatalf("error = %v, want JSON output hint", err)
		}
	})
	t.Run("runtime error", func(t *testing.T) {
		_, err := filterForTest(t, `{"state":1}`, ".state.name")
		if err == nil || !strings.Contains(err.Error(), "jq:") {
			t.Fatalf("error = %v, want jq runtime error", err)
		}
	})
}

// A late evaluation error must not leave the results produced before it.
func TestFilterJSONDiscardsOutputOnEvaluationError(t *testing.T) {
	got, err := filterForTest(t, `{}`, `0, error("boom")`)
	if err == nil {
		t.Fatal("expected evaluation error")
	}
	if got != "" {
		t.Fatalf("partial output was written: %q", got)
	}
}

// A late decode error must not leave results from earlier documents.
func TestFilterJSONDiscardsOutputOnDecodeError(t *testing.T) {
	got, err := filterForTest(t, "{\"state\":\"open\"}\n{bad", ".state")
	if err == nil {
		t.Fatal("expected decode error")
	}
	if got != "" {
		t.Fatalf("partial output was written: %q", got)
	}
}

func TestFilterJSONHonorsCanceledContext(t *testing.T) {
	code, err := compileJQ(".state")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var buf bytes.Buffer
	err = filterJSON(ctx, &buf, []byte(`{"state":"open"}`), code)
	if err == nil {
		t.Fatal("expected cancellation error")
	}
	if buf.Len() != 0 {
		t.Fatalf("output written after cancellation: %q", buf.String())
	}
}

func TestFilterJSONHonorsCancellationDuringEvaluation(t *testing.T) {
	code, err := compileJQ("def loop: loop; loop")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	var buf bytes.Buffer
	start := time.Now()
	err = filterJSON(ctx, &buf, []byte(`{}`), code)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("expected evaluation to stop")
	}
	if elapsed > 5*time.Second {
		t.Fatalf("cancellation took %v", elapsed)
	}
	if buf.Len() != 0 {
		t.Fatalf("output written after cancellation: %q", buf.String())
	}
}

func TestAddJQSupport(t *testing.T) {
	newCommand := func(jsonOutput *bool, web *bool, out *bytes.Buffer) (*cobra.Command, *cobra.Command) {
		root := &cobra.Command{Use: "root", SilenceErrors: true, SilenceUsage: true}
		child := &cobra.Command{
			Use: "view",
			RunE: func(cmd *cobra.Command, _ []string) error {
				if *jsonOutput {
					_, err := cmd.OutOrStdout().Write([]byte("{\n  \"state\": \"open\",\n  \"title\": \"Fix bug\"\n}\n"))
					return err
				}
				_, err := cmd.OutOrStdout().Write([]byte("State: open\n"))
				return err
			},
		}
		child.Flags().BoolVar(jsonOutput, "json", false, "Output as JSON")
		if web != nil {
			child.Flags().BoolVar(web, "web", false, "Open in browser")
		}
		root.AddCommand(child)
		root.SetOut(out)
		return root, child
	}

	t.Run("registers flag and implies JSON", func(t *testing.T) {
		var jsonOutput bool
		var out bytes.Buffer
		root, child := newCommand(&jsonOutput, nil, &out)
		AddJQSupport(root)

		if child.Flags().Lookup("jq") == nil {
			t.Fatal("--jq flag was not registered")
		}
		root.SetArgs([]string{"view", "--jq", ".state"})
		if err := root.Execute(); err != nil {
			t.Fatal(err)
		}
		if !jsonOutput {
			t.Fatal("--jq did not enable JSON output")
		}
		if got, want := out.String(), "open\n"; got != want {
			t.Fatalf("output = %q, want %q", got, want)
		}
	})

	t.Run("without flag keeps text output", func(t *testing.T) {
		var jsonOutput bool
		var out bytes.Buffer
		root, _ := newCommand(&jsonOutput, nil, &out)
		AddJQSupport(root)

		root.SetArgs([]string{"view"})
		if err := root.Execute(); err != nil {
			t.Fatal(err)
		}
		if got, want := out.String(), "State: open\n"; got != want {
			t.Fatalf("output = %q, want %q", got, want)
		}
	})

	t.Run("rejects web", func(t *testing.T) {
		var jsonOutput, web bool
		var out bytes.Buffer
		root, _ := newCommand(&jsonOutput, &web, &out)
		AddJQSupport(root)

		root.SetArgs([]string{"view", "--web", "--jq", ".state"})
		err := root.Execute()
		if err == nil || !strings.Contains(err.Error(), "cannot use --jq with --web") {
			t.Fatalf("error = %v, want web conflict", err)
		}
	})

	// Invalid programs must be rejected before RunE, so JSON write commands
	// cannot perform remote changes and then fail on a local typo.
	t.Run("invalid program does not run command", func(t *testing.T) {
		for _, expression := range []string{".state |", "missing_function"} {
			var jsonOutput bool
			var out bytes.Buffer
			runs := 0
			root, _ := newCommand(&jsonOutput, nil, &out)
			child, _, err := root.Find([]string{"view"})
			if err != nil {
				t.Fatal(err)
			}
			original := child.RunE
			child.RunE = func(c *cobra.Command, args []string) error {
				runs++
				return original(c, args)
			}
			AddJQSupport(root)

			root.SetArgs([]string{"view", "--jq", expression})
			err = root.Execute()
			if err == nil || !strings.Contains(err.Error(), "invalid jq expression") {
				t.Fatalf("%q: error = %v, want invalid jq expression", expression, err)
			}
			if runs != 0 {
				t.Fatalf("%q: command ran %d time(s) before validation", expression, runs)
			}
			if out.Len() != 0 {
				t.Fatalf("%q: output = %q, want none", expression, out.String())
			}
		}
	})

	t.Run("skips commands without json", func(t *testing.T) {
		root := &cobra.Command{Use: "root"}
		child := &cobra.Command{Use: "clone", RunE: func(*cobra.Command, []string) error { return nil }}
		root.AddCommand(child)
		AddJQSupport(root)
		if child.Flags().Lookup("jq") != nil {
			t.Fatal("--jq was added to a command without --json")
		}
	})
}

// Commands such as auth status and workflow validate write a complete report
// and then return an error. The report must still be filterable, while the
// command error keeps its exit status.
func TestAddJQSupportKeepsFailedReport(t *testing.T) {
	report := `{"localStatus":"missing","diagnostics":[{"message":"bad workflow"}]}`
	reportErr := errors.New("workflow is invalid")

	newCommand := func(output string) (*cobra.Command, *bytes.Buffer) {
		var jsonOutput bool
		root := &cobra.Command{Use: "root", SilenceErrors: true, SilenceUsage: true}
		child := &cobra.Command{
			Use: "view",
			RunE: func(cmd *cobra.Command, _ []string) error {
				if _, err := cmd.OutOrStdout().Write([]byte(output)); err != nil {
					return err
				}
				return reportErr
			},
		}
		child.Flags().BoolVar(&jsonOutput, "json", false, "Output as JSON")
		root.AddCommand(child)
		out := &bytes.Buffer{}
		root.SetOut(out)
		AddJQSupport(root)
		return root, out
	}

	t.Run("filters a complete report and keeps the command error", func(t *testing.T) {
		root, out := newCommand(report)
		root.SetArgs([]string{"view", "--jq", ".localStatus"})
		if err := root.Execute(); !errors.Is(err, reportErr) {
			t.Fatalf("error = %v, want %v", err, reportErr)
		}
		if got, want := out.String(), "missing\n"; got != want {
			t.Fatalf("output = %q, want %q", got, want)
		}
	})

	t.Run("jq failure discards the report and keeps the command error", func(t *testing.T) {
		root, out := newCommand(report)
		root.SetArgs([]string{"view", "--jq", `error("boom")`})
		if err := root.Execute(); !errors.Is(err, reportErr) {
			t.Fatalf("error = %v, want %v", err, reportErr)
		}
		if out.Len() != 0 {
			t.Fatalf("output = %q, want none", out.String())
		}
	})

	t.Run("invalid JSON discards the buffer and keeps the command error", func(t *testing.T) {
		root, out := newCommand("Workflow is invalid:\n")
		root.SetArgs([]string{"view", "--jq", "."})
		if err := root.Execute(); !errors.Is(err, reportErr) {
			t.Fatalf("error = %v, want %v", err, reportErr)
		}
		if out.Len() != 0 {
			t.Fatalf("output = %q, want none", out.String())
		}
	})
}
