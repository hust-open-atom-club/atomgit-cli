package cmdutil

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/itchyny/gojq"
	"github.com/spf13/cobra"
)

// AddJQSupport adds a --jq flag to each command that exposes --json. The flag
// filters the command's JSON output with an embedded gojq evaluator, so no
// system jq binary is required. --jq implies --json: users write
// "ag-cli pr view --jq '.state'" without passing --json.
//
// This helper wraps RunE instead of every output site. JSON commands already
// write through cmd.OutOrStdout(), so one wrapper covers all of them without
// changing call sites or the --json flag contract.
func AddJQSupport(root *cobra.Command) {
	if root == nil {
		return
	}
	for _, child := range root.Commands() {
		addJQSupport(child)
	}
}

func addJQSupport(cmd *cobra.Command) {
	for _, child := range cmd.Commands() {
		addJQSupport(child)
	}
	// Install once. A second pass would wrap RunE again and buffer output
	// that the first wrapper already handles.
	if cmd.Flags().Lookup("json") == nil || cmd.Flags().Lookup("jq") != nil || cmd.RunE == nil {
		return
	}

	cmd.Flags().String("jq", "", "Filter JSON output using a jq expression (implies --json)")
	run := cmd.RunE
	cmd.RunE = func(c *cobra.Command, args []string) error {
		flag := c.Flags().Lookup("jq")
		if flag == nil || !flag.Changed {
			return run(c, args)
		}
		// --web opens a browser and prints no JSON. Reject the combination
		// before setting --json, because Cobra has already validated the
		// web/json exclusion group.
		if web := c.Flags().Lookup("web"); web != nil && web.Changed {
			return errors.New("cannot use --jq with --web")
		}
		// Compile before RunE: many JSON commands perform writes, so a typo in
		// the expression must not change remote state first.
		code, err := compileJQ(flag.Value.String())
		if err != nil {
			return err
		}
		if err := c.Flags().Set("json", "true"); err != nil {
			return fmt.Errorf("enable JSON output for --jq: %w", err)
		}

		out := c.OutOrStdout()
		buffer := &bytes.Buffer{}
		c.SetOut(buffer)
		runErr := run(c, args)
		// Restore the writer before returning so error rendering never writes
		// into the discarded buffer.
		c.SetOut(out)
		// Some commands write a complete report and then return an error (for
		// example auth status or workflow validate). The report is still valid
		// jq input, so filter it and keep the command error. A jq or JSON
		// failure discards the staged result.
		var filtered bytes.Buffer
		if err := filterJSON(commandContext(c), &filtered, buffer.Bytes(), code); err != nil {
			if runErr != nil {
				return runErr
			}
			return err
		}
		if _, err := out.Write(filtered.Bytes()); err != nil && runErr == nil {
			return err
		}
		return runErr
	}
}

// commandContext returns the command context and falls back to the background
// context when Cobra did not install one.
func commandContext(c *cobra.Command) context.Context {
	if ctx := c.Context(); ctx != nil {
		return ctx
	}
	return context.Background()
}

// compileJQ validates the whole program, not only its syntax: undefined
// functions and bad arity are compile errors. Callers compile before running a
// command so invalid input cannot trigger side effects.
func compileJQ(expression string) (*gojq.Code, error) {
	query, err := gojq.Parse(expression)
	if err != nil {
		return nil, fmt.Errorf("invalid jq expression %q: %w", expression, err)
	}
	code, err := gojq.Compile(query)
	if err != nil {
		return nil, fmt.Errorf("invalid jq expression %q: %w", expression, err)
	}
	return code, nil
}

// filterJSON applies one compiled jq program to each JSON value in data.
// Multi-document output is valid: jq processes a stream, so each document is a
// separate input.
//
// Results are staged and written only after every document and iterator result
// succeeds. A late error must not leave partial output on stdout.
func filterJSON(ctx context.Context, w io.Writer, data []byte, code *gojq.Code) error {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil
	}

	var filtered bytes.Buffer
	decoder := json.NewDecoder(bytes.NewReader(data))
	// UseNumber keeps integers exact before gojq decides their type.
	decoder.UseNumber()
	for {
		var input any
		if err := decoder.Decode(&input); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return fmt.Errorf("--jq needs JSON output, but the command wrote invalid JSON: %w", err)
		}
		iterator := code.RunWithContext(ctx, input)
		for {
			result, ok := iterator.Next()
			if !ok {
				break
			}
			if jqErr, isErr := result.(error); isErr {
				return fmt.Errorf("jq: %w", jqErr)
			}
			if err := writeJQValue(&filtered, result); err != nil {
				return err
			}
		}
	}

	_, err := w.Write(filtered.Bytes())
	return err
}

// writeJQValue prints strings without quotes, matching jq and gh. Other
// values use compact JSON so scripts can parse each line on its own.
func writeJQValue(w io.Writer, value any) error {
	if text, ok := value.(string); ok {
		_, err := io.WriteString(w, text+"\n")
		return err
	}

	encoded, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("encode jq result: %w", err)
	}
	// Keep parity with WriteJSON: DEL must not reach the sanitizer, which
	// would emit \x7f and corrupt the JSON escape.
	encoded = bytes.ReplaceAll(encoded, []byte{0x7f}, []byte(`\u007f`))
	_, err = w.Write(append(encoded, '\n'))
	return err
}
