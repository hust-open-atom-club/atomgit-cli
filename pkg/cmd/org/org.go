package org

import (
	"fmt"
	"io"
	"net/url"
	"strings"
	"text/tabwriter"
	"unicode"

	"atomgit.com/hust-open-atom-club/atomgit-cli/internal/api"
	"atomgit.com/hust-open-atom-club/atomgit-cli/internal/commandschema"
	"atomgit.com/hust-open-atom-club/atomgit-cli/pkg/cmdutil"
	"github.com/spf13/cobra"
)

const defaultOrganizationListLimit = 30

type listOptions struct {
	Limit int
	JSON  bool
}

type organizationJSON struct {
	ID          int64  `json:"id"`
	Path        string `json:"path"`
	Name        string `json:"name"`
	URL         string `json:"url"`
	Description string `json:"description"`
}

// userOrganizationsJSON wraps organization results with the queried login so a
// machine consumer can tell which user the list belongs to.
type userOrganizationsJSON struct {
	Login         string             `json:"login"`
	Organizations []organizationJSON `json:"organizations"`
}

func NewCmdOrg(f *cmdutil.Factory) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "org",
		Short: "Manage organizations",
		Long:  "Create and edit organizations, list organizations associated with your AtomGit account or a specified user, invite or remove members, inspect organization details, members, followers, repositories, Actions runner groups, and runner job history, and manage organization discussions.",
	}
	cmd.AddCommand(newCmdOrgList(f))
	cmd.AddCommand(newCmdOrgCreate(f))
	cmd.AddCommand(newCmdOrgEdit(f))
	cmd.AddCommand(newCmdOrgView(f))
	cmd.AddCommand(newCmdOrgMembers(f))
	cmd.AddCommand(newCmdOrgMember(f))
	cmd.AddCommand(newCmdOrgRoles(f))
	cmd.AddCommand(newCmdOrgFollowers(f))
	cmd.AddCommand(newCmdOrgRepos(f))
	cmd.AddCommand(newCmdOrgRunnerGroup(f))
	cmd.AddCommand(newCmdOrgRunnerJobHistory(f))
	cmd.AddCommand(newCmdOrgDiscussion(f))
	return cmd
}

func newCmdOrgList(f *cmdutil.Factory) *cobra.Command {
	opts := &listOptions{Limit: defaultOrganizationListLimit}
	cmd := &cobra.Command{
		Use:   "list [<username>]",
		Short: "List organizations for the authenticated user or a specified user",
		Long: `List organizations for the authenticated user, or for an explicitly specified user.

Without a username the authenticated-user endpoint (/users/orgs) is used and the
existing JSON array output is preserved. With a username the command reads
/users/{username}/orgs, URL-encodes the username, and wraps JSON output with the
queried login. Authentication is required for both forms.`,
		Example: `  ag-cli org list
  ag-cli org list --limit 100
  ag-cli org list alice
  ag-cli org list alice --limit 100
  ag-cli org list --json
  ag-cli org list alice --json`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runOrgList(cmd.OutOrStdout(), f, opts, args)
		},
	}
	cmd.Flags().IntVarP(&opts.Limit, "limit", "L", defaultOrganizationListLimit, "Maximum number of organizations to list")
	cmd.Flags().BoolVar(&opts.JSON, "json", false, "Output organizations as JSON")
	commandschema.Annotate(cmd, commandschema.Metadata{
		Positionals: &commandschema.Positionals{
			MinCount:    0,
			MaxCount:    1,
			Description: "Optional explicit username; omit it to list organizations for the authenticated user.",
		},
		Output:  "text,json",
		Effects: "read",
		Notes: []string{
			"Requires authentication for both the authenticated-user and explicit-user endpoints.",
			"An explicit username is URL-encoded, and JSON output wraps the organizations with the queried login; omitting the username preserves the existing array output.",
		},
	})
	return cmd
}

func runOrgList(out io.Writer, f *cmdutil.Factory, opts *listOptions, args []string) error {
	if opts.Limit <= 0 {
		return fmt.Errorf("invalid limit: %d (must be positive)", opts.Limit)
	}

	username := ""
	if len(args) == 1 {
		username = args[0]
		if !validUsername(username) {
			return fmt.Errorf("invalid username %q: expected a non-empty user name without whitespace, control characters, or path/query separators", args[0])
		}
	}

	token, err := f.Config.GetToken()
	if err != nil {
		return cmdutil.AuthenticationError(err)
	}
	client, err := f.NewAPIClient(token)
	if err != nil {
		return err
	}

	var organizations []api.Organization
	if username == "" {
		organizations, err = api.GetPaginated[api.Organization](client, opts.Limit, func(page, perPage int) string {
			return fmt.Sprintf("/users/orgs?page=%d&per_page=%d", page, perPage)
		})
		if err != nil {
			return fmt.Errorf("failed to list organizations: %w", err)
		}
	} else {
		organizations, err = api.ListUserOrganizations(client, username, opts.Limit)
		if err != nil {
			return fmt.Errorf("failed to list organizations for user %q: %w", username, err)
		}
	}

	host := f.Config.GetHost()
	if opts.JSON {
		items := organizationsJSON(organizations, host)
		if username == "" {
			return cmdutil.WriteJSON(out, items)
		}
		return cmdutil.WriteJSON(out, userOrganizationsJSON{Login: username, Organizations: items})
	}
	if len(organizations) == 0 {
		if username == "" {
			_, err := fmt.Fprintln(out, "No organizations found.")
			return err
		}
		_, err := fmt.Fprintf(out, "No organizations found for user %q.\n", username)
		return err
	}

	if username != "" {
		if _, err := fmt.Fprintf(out, "Organizations for user %q:\n", username); err != nil {
			return err
		}
	}
	w := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(w, "PATH\tNAME\tURL")
	for _, organization := range organizations {
		fmt.Fprintf(w, "%s\t%s\t%s\n", organizationPath(organization), displayValue(organization.Name), organizationURL(organization, host))
	}
	return w.Flush()
}

// validUsername reports whether username is safe to embed as a single URL path
// segment. It rejects whitespace, control characters, path/query separators, and
// the dot segments HTTP clients normalize before any request is made.
func validUsername(username string) bool {
	if username == "" || username == "." || username == ".." {
		return false
	}
	if strings.ContainsAny(username, "/\\?#") {
		return false
	}
	for _, r := range username {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func organizationsJSON(organizations []api.Organization, host string) []organizationJSON {
	result := make([]organizationJSON, len(organizations))
	for index, organization := range organizations {
		result[index] = organizationJSON{
			ID:          organization.ID,
			Path:        organizationPath(organization),
			Name:        organization.Name,
			URL:         organizationURL(organization, host),
			Description: organization.Description,
		}
	}
	return result
}

func organizationPath(organization api.Organization) string {
	if path := strings.TrimSpace(organization.Path); path != "" {
		return path
	}
	return strings.TrimSpace(organization.Login)
}

func organizationURL(organization api.Organization, host string) string {
	if webURL := strings.TrimSpace(organization.HTMLURL); webURL != "" {
		return webURL
	}
	path := organizationPath(organization)
	if path == "" {
		return "-"
	}
	host = strings.TrimRight(strings.TrimSpace(host), "/")
	if host == "" {
		host = "atomgit.com"
	}
	if !strings.Contains(host, "://") {
		host = "https://" + host
	}
	return host + "/" + url.PathEscape(path)
}

func displayValue(value string) string {
	value = strings.Join(strings.Fields(value), " ")
	if value == "" {
		return "-"
	}
	return value
}
