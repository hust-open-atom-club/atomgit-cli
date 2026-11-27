package cmdutil

import (
	"bytes"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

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
			var buf bytes.Buffer
			if err := filterJSON(&buf, []byte(tt.input), tt.expression); err != nil {
				t.Fatalf("filterJSON() error = %v", err)
			}
			if got := buf.String(); got != tt.want {
				t.Fatalf("output = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestFilterJSONErrors(t *testing.T) {
	t.Run("invalid expression", func(t *testing.T) {
		err := filterJSON(&bytes.Buffer{}, []byte(`{}`), ".state |")
		if err == nil || !strings.Contains(err.Error(), "invalid jq expression") {
			t.Fatalf("error = %v, want invalid jq expression", err)
		}
	})
	t.Run("invalid JSON", func(t *testing.T) {
		err := filterJSON(&bytes.Buffer{}, []byte("State: open\n"), ".state")
		if err == nil || !strings.Contains(err.Error(), "needs JSON output") {
			t.Fatalf("error = %v, want JSON output hint", err)
		}
	})
	t.Run("runtime error", func(t *testing.T) {
		err := filterJSON(&bytes.Buffer{}, []byte(`{"state":1}`), ".state.name")
		if err == nil || !strings.Contains(err.Error(), "jq:") {
			t.Fatalf("error = %v, want jq runtime error", err)
		}
	})
}

func TestAddJQSupport(t *testing.T) {
	newCommand := func(jsonOutput *bool, web *bool, out *bytes.Buffer) (*cobra.Command, *cobra.Command) {
		root := &cobra.Command{Use: "root", SilenceErrors: true}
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
