// Package diagnose traces one normal CLI invocation without replaying it.
package diagnose

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"time"

	"atomgit.com/hust-open-atom-club/atomgit-cli/internal/api"
	"atomgit.com/hust-open-atom-club/atomgit-cli/internal/commandschema"
	"atomgit.com/hust-open-atom-club/atomgit-cli/internal/version"
	"github.com/spf13/cobra"
)

// NewCmdDiagnose delegates to the root execution path, including its normal
// credential initialization, alias expansion, validation and interaction.
func NewCmdDiagnose(execute func(*cobra.Command, []string) error) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "diagnose -- <command> [args...]",
		Short: "Trace one command with bounded, redacted diagnostics on stderr",
		Long: `Run one command with its usual behavior, interaction, stdout and exit status.
Diagnostics go to stderr and never include arguments, bodies, credentials or
raw URLs. Write commands retain their normal side effects. No report is uploaded.
Use doctor for a predefined read-only health check instead.`,
		Example: "  ag-cli diagnose -- repo view owner/repo --json\n  ag-cli diagnose -- doctor --live\n  ag-cli diagnose -- pr list 2>diagnose.log",
		Args: func(c *cobra.Command, args []string) error {
			if c.ArgsLenAtDash() != 0 || len(args) == 0 {
				return fmt.Errorf("use diagnose -- <command> [args...]")
			}
			if api.DiagnosticsEnabled(c.Context()) {
				return fmt.Errorf("diagnose cannot be nested")
			}
			return nil
		},
		// The wrapper itself must not load credentials. Only the selected target
		// runs the root hook, preserving doctor/schema/auth-status exceptions.
		PersistentPreRunE:  func(*cobra.Command, []string) error { return nil },
		PersistentPostRunE: func(*cobra.Command, []string) error { return nil },
		RunE: func(c *cobra.Command, args []string) error {
			report := api.NewDiagnostics(c.ErrOrStderr())
			previous := c.Context()
			ctx := api.WithDiagnostics(previous, report)
			c.SetContext(ctx)
			defer c.SetContext(previous)
			report.Record(api.DiagnosticEvent{Event: "start", Version: version.Get().Version, Platform: runtime.GOOS + "/" + runtime.GOARCH})
			started := time.Now()
			err := execute(c, args)
			outcome := "success"
			if err != nil {
				outcome = "failed"
				switch {
				case errors.Is(err, context.DeadlineExceeded), ctx.Err() == context.DeadlineExceeded:
					outcome = "timeout"
				case errors.Is(err, context.Canceled), ctx.Err() == context.Canceled:
					outcome = "canceled"
				}
			}
			report.Record(api.DiagnosticEvent{Event: "finish", Outcome: outcome, DurationMS: time.Since(started).Milliseconds()})
			return err
		},
	}
	commandschema.Annotate(cmd, commandschema.Metadata{
		Positionals: &commandschema.Positionals{MinCount: 1, MaxCount: -1, Description: "Target command and arguments after --."},
		Output:      "raw", Effects: "conditional",
		Notes: []string{"Executes the target once with its normal side effects and credential initialization. Diagnostics are limited to 128 events / 64 KiB, independent of --raw-output. No automatic upload."},
	})
	return cmd
}
