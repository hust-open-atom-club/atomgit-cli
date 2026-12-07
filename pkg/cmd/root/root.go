package root

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"atomgit.com/hust-open-atom-club/atomgit-cli/internal/api"
	"atomgit.com/hust-open-atom-club/atomgit-cli/internal/config"
	"atomgit.com/hust-open-atom-club/atomgit-cli/pkg/cmd/alias"
	apiCmd "atomgit.com/hust-open-atom-club/atomgit-cli/pkg/cmd/api"
	"atomgit.com/hust-open-atom-club/atomgit-cli/pkg/cmd/auth"
	"atomgit.com/hust-open-atom-club/atomgit-cli/pkg/cmd/branch"
	"atomgit.com/hust-open-atom-club/atomgit-cli/pkg/cmd/browse"
	"atomgit.com/hust-open-atom-club/atomgit-cli/pkg/cmd/commit"
	"atomgit.com/hust-open-atom-club/atomgit-cli/pkg/cmd/diagnose"
	"atomgit.com/hust-open-atom-club/atomgit-cli/pkg/cmd/discussion"
	"atomgit.com/hust-open-atom-club/atomgit-cli/pkg/cmd/doctor"
	"atomgit.com/hust-open-atom-club/atomgit-cli/pkg/cmd/issue"
	"atomgit.com/hust-open-atom-club/atomgit-cli/pkg/cmd/kanban"
	"atomgit.com/hust-open-atom-club/atomgit-cli/pkg/cmd/label"
	"atomgit.com/hust-open-atom-club/atomgit-cli/pkg/cmd/license"
	"atomgit.com/hust-open-atom-club/atomgit-cli/pkg/cmd/milestone"
	"atomgit.com/hust-open-atom-club/atomgit-cli/pkg/cmd/notification"
	"atomgit.com/hust-open-atom-club/atomgit-cli/pkg/cmd/org"
	"atomgit.com/hust-open-atom-club/atomgit-cli/pkg/cmd/pr"
	"atomgit.com/hust-open-atom-club/atomgit-cli/pkg/cmd/release"
	"atomgit.com/hust-open-atom-club/atomgit-cli/pkg/cmd/repo"
	runcmd "atomgit.com/hust-open-atom-club/atomgit-cli/pkg/cmd/run"
	"atomgit.com/hust-open-atom-club/atomgit-cli/pkg/cmd/runner"
	"atomgit.com/hust-open-atom-club/atomgit-cli/pkg/cmd/schema"
	"atomgit.com/hust-open-atom-club/atomgit-cli/pkg/cmd/search"
	key "atomgit.com/hust-open-atom-club/atomgit-cli/pkg/cmd/ssh-key"
	"atomgit.com/hust-open-atom-club/atomgit-cli/pkg/cmd/tag"
	"atomgit.com/hust-open-atom-club/atomgit-cli/pkg/cmd/update"
	"atomgit.com/hust-open-atom-club/atomgit-cli/pkg/cmd/user"
	"atomgit.com/hust-open-atom-club/atomgit-cli/pkg/cmd/version"
	"atomgit.com/hust-open-atom-club/atomgit-cli/pkg/cmd/workflow"
	"atomgit.com/hust-open-atom-club/atomgit-cli/pkg/cmdutil"
	"github.com/spf13/cobra"
)

func NewCmdRoot(f *cmdutil.Factory) (*cobra.Command, error) {
	return newCmdRootWithWriters(f, os.Stdout, os.Stderr)
}

func newCmdRootWithWriters(f *cmdutil.Factory, stdout, stderr io.Writer) (*cobra.Command, error) {
	cmd := &cobra.Command{
		Use:           "ag-cli <command> <subcommand> [flags]",
		Short:         "AtomGit CLI",
		Long:          `Work seamlessly with AtomGit from the command line.`,
		Version:       version.Text(),
		SilenceErrors: true,
		SilenceUsage:  true,
	}
	if f != nil {
		// Resolve the context lazily so ExecuteContext can install it after the
		// command tree and its shared factory have already been constructed.
		f.Context = cmd.Context
	}
	cmd.SetVersionTemplate(`{{.Version}}`)
	cmd.Flags().Bool("version", false, "Show version information")

	cmd.PersistentFlags().BoolP("help", "h", false, "Show help for command")
	baseURLHelp := "Override the API server origin for this command only"
	if f != nil {
		cmd.PersistentFlags().StringVar(&f.TokenOverride, "token", "", "Use an access token for this command only")
		cmd.PersistentFlags().StringVar(&f.BaseURL, "base-url", api.BaseURL, baseURLHelp)
	} else {
		cmd.PersistentFlags().String("token", "", "Use an access token for this command only")
		cmd.PersistentFlags().String("base-url", api.BaseURL, baseURLHelp)
	}

	// Sanitize by default even when output is piped: a downstream program may
	// forward bytes to a terminal. Machine consumers can explicitly opt into
	// byte-for-byte output with --raw-output.
	safeOut := cmdutil.NewSanitizingWriter(stdout)
	safeErr := cmdutil.NewSanitizingWriter(stderr)
	if f != nil {
		f.ErrorWriter = safeErr
	}
	cmd.SetOut(safeOut)
	cmd.SetErr(safeErr)
	var rawOutput bool
	cmd.PersistentFlags().BoolVar(&rawOutput, "raw-output", false, "Disable terminal output sanitization for machine processing")
	cmd.PersistentPreRunE = func(*cobra.Command, []string) error {
		updateBashCompletionHelp(cmd)
		if f != nil {
			f.TokenOverrideSet = cmd.PersistentFlags().Changed("token")
			f.BaseURLOverrideSet = cmd.PersistentFlags().Changed("base-url")
		}
		if f != nil && (f.BaseURL != "" || f.BaseURLOverrideSet) {
			normalized, err := cmdutil.NormalizeBaseURL(f.BaseURL)
			if err != nil {
				return err
			}
			f.BaseURL = normalized
		}
		if f != nil {
			f.ApplyTokenOverride()
		}
		if err := safeOut.SetRaw(rawOutput); err != nil {
			return fmt.Errorf("configure stdout: %w", err)
		}
		if err := safeErr.SetRaw(rawOutput); err != nil {
			return fmt.Errorf("configure stderr: %w", err)
		}
		return nil
	}

	// Add commands
	cmd.AddCommand(doctor.NewCmdDoctor(f))
	cmd.AddCommand(diagnose.NewCmdDiagnose(func(c *cobra.Command, args []string) error {
		expanded, err := ExpandAlias(cmd, args)
		if err != nil {
			return err
		}
		if target, _, findErr := cmd.Find(expanded); findErr == nil && target != nil {
			// Cobra caches the inherited context on the selected command. Restore
			// it so reusing a command tree cannot enable tracing on a later call.
			targetContext := target.Context()
			defer target.SetContext(targetContext)
			api.EmitDiagnostic(c.Context(), api.DiagnosticEvent{Event: "command", Source: target.CommandPath()})
		}
		previous := cmd.Context()
		defer cmd.SetContext(previous)
		cmd.SetArgs(expanded)
		return cmd.ExecuteContext(c.Context())
	}))
	cmd.AddCommand(schema.NewCmdSchema())
	cmd.AddCommand(apiCmd.NewCmdAPI(f))
	cmd.AddCommand(repo.NewCmdRepo(f))
	cmd.AddCommand(runner.NewCmdRunner(f))
	cmd.AddCommand(branch.NewCmdBranch(f))
	cmd.AddCommand(commit.NewCmdCommit(f))
	cmd.AddCommand(pr.NewCmdPR(f))
	cmd.AddCommand(issue.NewCmdIssue(f))
	cmd.AddCommand(kanban.NewCmdKanban(f))
	cmd.AddCommand(label.NewCmdLabel(f))
	cmd.AddCommand(milestone.NewCmdMilestone(f))
	cmd.AddCommand(notification.NewCmdNotification(f))
	cmd.AddCommand(release.NewCmdRelease(f))
	cmd.AddCommand(runcmd.NewCmdRun(f))
	cmd.AddCommand(workflow.NewCmdWorkflow(f))
	cmd.AddCommand(tag.NewCmdTag(f))
	cmd.AddCommand(auth.NewCmdAuth(f))
	cmd.AddCommand(browse.NewCmdBrowse(f))
	cmd.AddCommand(key.NewCmdSSHKey(f))
	cmd.AddCommand(license.NewCmdLicense(f))
	cmd.AddCommand(org.NewCmdOrg(f))
	cmd.AddCommand(user.NewCmdUser(f))
	cmd.AddCommand(search.NewCmdSearch(f))
	cmd.AddCommand(discussion.NewCmdDiscussion(f))
	cmd.AddCommand(update.NewCmdUpdate(f))
	cmd.AddCommand(update.NewCmdCheckUpdate(f))
	cmd.AddCommand(version.NewCmdVersion())
	cmd.AddCommand(alias.NewCmdAlias(f))

	// Install --jq after every command is registered: the helper walks the
	// tree and attaches to commands that already expose --json.
	cmdutil.AddJQSupport(cmd)

	// Cobra creates completion commands lazily; keep its generators unchanged.
	defaultHelp := cmd.HelpFunc()
	cmd.SetHelpFunc(func(helpCmd *cobra.Command, args []string) {
		updateBashCompletionHelp(cmd)
		defaultHelp(helpCmd, args)
	})

	return cmd, nil
}

// Update Cobra's lazily initialized metadata for both help and schema output.
func updateBashCompletionHelp(cmd *cobra.Command) {
	for _, completion := range cmd.Commands() {
		if completion.Name() != "completion" {
			continue
		}
		for _, shell := range completion.Commands() {
			if shell.Name() != "bash" {
				continue
			}
			shell.Long = strings.ReplaceAll(shell.Long,
				fmt.Sprintf("%s completion bash > /etc/bash_completion.d/%s", cmd.Name(), cmd.Name()),
				fmt.Sprintf("%s completion bash | sudo tee /etc/bash_completion.d/%s >/dev/null", cmd.Name(), cmd.Name()))
			shell.Long = strings.ReplaceAll(shell.Long,
				fmt.Sprintf("%s completion bash > $(brew --prefix)/etc/bash_completion.d/%s", cmd.Name(), cmd.Name()),
				fmt.Sprintf("%s completion bash | tee \"$(brew --prefix)/etc/bash_completion.d/%s\" >/dev/null", cmd.Name(), cmd.Name()))
		}
	}
}

// ExpandAlias replaces the first invocation argument with its configured
// alias expansion, if one exists. Built-in commands always take precedence
// over aliases with the same name, and root-level flags (e.g. --raw-output,
// --version) are skipped so that `ag-cli --raw-output <alias>` still expands.
func ExpandAlias(cmd *cobra.Command, args []string) ([]string, error) {
	// Root-level flags precede the command word; skip them when locating
	// the token that may be an alias.
	idx := 0
	for idx < len(args) && strings.HasPrefix(args[idx], "-") {
		idx++
	}
	if idx >= len(args) {
		return args, nil
	}
	// A built-in command wins over an alias that happens to share its name.
	if c, _, err := cmd.Find(args); err == nil && c != nil && c != cmd {
		return args, nil
	}
	aliases, err := config.LoadAliases()
	if err != nil {
		// A corrupted alias file must not take the whole CLI down: warn and
		// fall back to no aliases so every other command keeps working. The
		// alias subcommands still surface the underlying error.
		fmt.Fprintf(cmd.ErrOrStderr(), "warning: failed to load aliases, continuing without them: %v\n", err)
		return args, nil
	}
	expansion, ok := aliases[args[idx]]
	if !ok {
		return args, nil
	}
	if strings.HasPrefix(expansion, "!") {
		return nil, errors.New("shell-style aliases (starting with '!') are not supported")
	}
	expanded := make([]string, 0, len(args)-1+idx)
	expanded = append(expanded, args[:idx]...)
	expanded = append(expanded, alias.SplitExpansion(expansion)...)
	expanded = append(expanded, args[idx+1:]...)
	return expanded, nil
}
