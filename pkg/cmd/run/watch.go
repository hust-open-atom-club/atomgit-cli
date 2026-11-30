package run

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	"atomgit.com/hust-open-atom-club/atomgit-cli/internal/api/actions"
	"atomgit.com/hust-open-atom-club/atomgit-cli/internal/commandschema"
	"atomgit.com/hust-open-atom-club/atomgit-cli/pkg/cmdutil"
	"github.com/spf13/cobra"
)

const (
	defaultWatchInterval = 3 * time.Second
	minimumWatchInterval = time.Second
)

// terminalRunStatuses are the run states that stop polling. AtomGit reports
// success as COMPLETED and failure as FAILED; CANCELED and IGNORED are also
// final. Unknown values keep polling so a new server state never ends a watch
// before the run actually stops.
var terminalRunStatuses = map[string]bool{
	"COMPLETED": true,
	"FAILED":    true,
	"CANCELED":  true,
	"CANCELLED": true,
	"IGNORED":   true,
}

type watchOptions struct {
	Interval   time.Duration
	ExitStatus bool
}

func newCmdRunWatch(f *cmdutil.Factory) *cobra.Command {
	opts := watchOptions{Interval: defaultWatchInterval}

	cmd := &cobra.Command{
		Use:   "watch [<owner>/<repo>] <run-id>",
		Short: "Watch a workflow run until it finishes",
		Example: `  ag-cli run watch owner/repo 12345
  ag-cli run watch 12345 --interval 5s
  ag-cli run watch owner/repo 12345 --exit-status`,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if opts.Interval < minimumWatchInterval {
				return fmt.Errorf("invalid interval: %s (must be at least %s)", opts.Interval, minimumWatchInterval)
			}
			repository, remaining, err := cmdutil.ResolveRepositoryFromArgs(f, args, 1)
			if err != nil {
				return err
			}
			return runWatch(cmd, f, opts, repository.String(), remaining[0])
		},
	}
	cmdutil.AddRepositoryContextHelp(cmd)

	cmd.Flags().DurationVarP(&opts.Interval, "interval", "i", defaultWatchInterval, "Polling interval (at least 1s)")
	cmd.Flags().BoolVar(&opts.ExitStatus, "exit-status", false, "Exit with a non-zero status when the run does not complete successfully")
	commandschema.Annotate(cmd, commandschema.Metadata{
		Positionals: &commandschema.Positionals{MinCount: 1, MaxCount: 2, Description: "Run ID, optionally preceded by owner/repo."},
		Output:      "text",
		Effects:     "read",
		Notes: []string{
			"Requires authentication. Polls GET /api/v8/repos/{owner}/{repo}/actions/runs/{run_id} until the run reaches a terminal status.",
			"Terminal statuses are COMPLETED, FAILED, CANCELED, and IGNORED. Unknown statuses keep polling.",
			"--exit-status returns a non-zero exit code for any terminal status other than COMPLETED.",
			"Polling stops when the command context is canceled.",
		},
	})

	return cmd
}

func runWatch(cmd *cobra.Command, f *cmdutil.Factory, opts watchOptions, repository, runID string) error {
	runID = strings.TrimSpace(runID)
	if runID == "" {
		return fmt.Errorf("run ID must not be empty")
	}
	owner, repo, err := parseRepository(repository)
	if err != nil {
		return err
	}
	token, err := requireToken(f)
	if err != nil {
		return err
	}
	client, err := newActionsClient(f, token)
	if err != nil {
		return err
	}

	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}

	return watchRun(ctx, cmd.OutOrStdout(), f, opts, client, owner, repo, runID)
}

func watchRun(ctx context.Context, out io.Writer, f *cmdutil.Factory, opts watchOptions, client *actions.Client, owner, repo, runID string) error {
	previous := ""
	printedHeader := false

	for {
		workflowRun, err := client.GetRun(owner, repo, runID)
		if err != nil {
			return fmt.Errorf("watch workflow run %s: %w", runID, err)
		}

		status := strings.ToUpper(strings.TrimSpace(workflowRun.Status))
		if !printedHeader {
			if _, err := fmt.Fprintf(out, "Run: %s\n", singleLine(fallback(workflowRun.WorkflowRunID, runID))); err != nil {
				return err
			}
			if _, err := fmt.Fprintf(out, "Workflow: %s\n", singleLine(fallback(workflowRun.WorkflowName, "-"))); err != nil {
				return err
			}
			if _, err := fmt.Fprintf(out, "Branch: %s\n", singleLine(fallback(workflowRun.HeadBranch, "-"))); err != nil {
				return err
			}
			if _, err := fmt.Fprintf(out, "URL: %s\n", workflowRunURL(f, owner, repo, runID)); err != nil {
				return err
			}
			printedHeader = true
		}

		if status == "" {
			status = "UNKNOWN"
		}
		if status != previous {
			if _, err := fmt.Fprintf(out, "Status: %s\n", status); err != nil {
				return err
			}
			previous = status
		}

		if !terminalRunStatuses[status] {
			if err := waitForWatchPoll(ctx, opts.Interval); err != nil {
				return err
			}
			continue
		}

		if _, err := fmt.Fprintf(out, "Run %s finished with status %s.\n", singleLine(runID), status); err != nil {
			return err
		}
		if opts.ExitStatus && status != "COMPLETED" {
			return fmt.Errorf("workflow run %s finished with status %s", runID, status)
		}
		return nil
	}
}

func waitForWatchPoll(ctx context.Context, interval time.Duration) error {
	timer := time.NewTimer(interval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
