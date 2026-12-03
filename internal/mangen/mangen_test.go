package mangen_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"

	"atomgit.com/hust-open-atom-club/atomgit-cli/internal/mangen"
	rootcmd "atomgit.com/hust-open-atom-club/atomgit-cli/pkg/cmd/root"
	"atomgit.com/hust-open-atom-club/atomgit-cli/pkg/cmdutil"
	"github.com/spf13/cobra"
)

func pageMap(t *testing.T, root *cobra.Command) map[string]string {
	t.Helper()
	pages, err := mangen.Generate(root, mangen.Header{Version: "v1.2.3", Date: "2026-10-07"})
	if err != nil {
		t.Fatal(err)
	}
	out := make(map[string]string)
	var names []string
	for _, page := range pages {
		out[page.Name] = string(page.Data)
		names = append(names, page.Name)
	}
	if !sort.StringsAreSorted(names) {
		t.Fatal("manual filenames are not sorted")
	}
	return out
}

func TestMetadataPolicyAndNavigation(t *testing.T) {
	fail := func(*cobra.Command, []string) error { t.Fatal("executed command or hook"); return nil }
	root := &cobra.Command{Use: "ag-cli <command>", Short: "Root", RunE: fail, PersistentPreRunE: fail}
	root.PersistentFlags().String("host", "atomgit.com", "API host")
	root.PersistentFlags().Bool("hidden", false, "must not appear")
	if err := root.PersistentFlags().MarkHidden("hidden"); err != nil {
		t.Fatal(err)
	}
	child := &cobra.Command{Use: "zebra [name]", Short: "Example", Long: ".SH injected\n'break\npath \\server - option", Aliases: []string{"z", "a"}, Example: "  ag-cli zebra --file x\n    .literal\n\n  'literal", RunE: fail}
	child.Flags().StringP("file", "f", "C:\\tmp", "File path")
	child.Flags().Bool("legacy", false, "Visible deprecated flag")
	child.Flags().Lookup("legacy").Deprecated = "use --file instead"
	child.Flags().StringP("retired-short", "r", "", "Flag with retired shorthand")
	child.Flags().Lookup("retired-short").ShorthandDeprecated = "use long form"
	child.Flags().Int("optional", 42, "Optional argument")
	child.Flags().Lookup("optional").NoOptDefVal = "7"
	root.AddCommand(child, &cobra.Command{Use: "alpha"}, &cobra.Command{Use: "old", Deprecated: "use zebra"})
	hidden := &cobra.Command{Use: "secret", Hidden: true}
	hidden.AddCommand(&cobra.Command{Use: "visible"})
	root.AddCommand(hidden)
	pages := pageMap(t, root)
	if len(pages) != 3 {
		t.Fatalf("pages = %v", pages)
	}
	for _, want := range []string{`.SH SYNOPSIS`, `ag\-cli zebra [name] [flags]`, `.SH INHERITED OPTIONS`, `atomgit.com`, `.SH ALIASES`, `a, z`, `.SH EXAMPLES`, `.SH SEE ALSO`, `Default: \(dqC:\etmp\(dq.`, `Deprecated: use \-\-file instead`, `Value when specified without an argument: \(dq7\(dq.`, `Deprecated shorthand \-r: use long form`, `\&.SH injected`, `\&'break`, `path \eserver \- option`, `\&    .literal`} {
		if !strings.Contains(pages["ag-cli-zebra.1"], want) {
			t.Errorf("child manual missing %q", want)
		}
	}
	if strings.Contains(pages["ag-cli-zebra.1"], "must not appear") {
		t.Fatal("hidden flag was included")
	}
	if strings.Contains(pages["ag-cli-alpha.1"], ".SH OPTIONS") {
		t.Fatal("no-local-options command has an options section")
	}
	for _, data := range pages {
		refs := regexp.MustCompile(`\\fB([^\n]+)\\fR\(1\)`).FindAllStringSubmatch(data, -1)
		for _, ref := range refs {
			name := strings.ReplaceAll(ref[1], `\-`, "-")
			if _, ok := pages[name+".1"]; !ok {
				t.Errorf("dangling SEE ALSO reference %s", name)
			}
		}
	}
}

type forbiddenConfig struct{}

func (forbiddenConfig) GetToken() (string, error) { panic("read credentials") }
func (forbiddenConfig) GetUser() (string, error)  { panic("read account") }
func (forbiddenConfig) GetHost() string           { panic("read host") }

func TestActualTreeIsOfflineCompleteAndDeterministic(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	if err := os.MkdirAll(filepath.Join(home, "ag-cli"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "ag-cli", "token.json"), []byte("broken config"), 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := rootcmd.NewCmdRoot(&cmdutil.Factory{Config: forbiddenConfig{}})
	if err != nil {
		t.Fatal(err)
	}
	first := pageMap(t, root)
	for _, action := range []string{"cancel", "stop", "rerun", "retry"} {
		for _, want := range []string{`\-\-yes`, "HTTP 200", "success=true", "confirmation", "never automatically retried or redirected"} {
			if !strings.Contains(first["ag-cli-run-"+action+".1"], want) {
				t.Errorf("run %s manual missing %q", action, want)
			}
		}
	}
	for _, want := range []string{`\-\-action\-pipeline\-enabled`, `\-\-branch\-name\-regex`, `\-\-yes`, "never automatically retried or redirected", "no independent readback"} {
		if !strings.Contains(first["ag-cli-repo-settings-edit.1"], want) {
			t.Errorf("repository settings edit manual missing %q", want)
		}
	}
	for _, want := range []string{`\-\-json`, "null", "Requires authentication"} {
		if !strings.Contains(first["ag-cli-repo-settings-view.1"], want) {
			t.Errorf("repository settings view manual missing %q", want)
		}
	}
	for _, want := range []string{`\-\-json`, "selected=false", "Requires authentication", "unknown fields", "No roles are modified"} {
		if !strings.Contains(first["ag-cli-repo-permissions.1"], want) {
			t.Errorf("repository permissions manual missing %q", want)
		}
	}
	for _, want := range []string{`\-\-limit`, `\-\-json`, "<username>", "anonymously"} {
		if !strings.Contains(first["ag-cli-user-followers.1"], want) {
			t.Errorf("user followers manual missing %q", want)
		}
	}
	for _, want := range []string{`\-\-limit`, `\-\-json`, "<username>", "organizations", "Authentication is required"} {
		if !strings.Contains(first["ag-cli-org-list.1"], want) {
			t.Errorf("org list manual missing %q", want)
		}
	}
	second := pageMap(t, root)
	if !reflect.DeepEqual(first, second) {
		t.Fatal("generation is not deterministic")
	}
	var visit func(*cobra.Command)
	visit = func(cmd *cobra.Command) {
		if cmd.Hidden || cmd.Deprecated != "" {
			return
		}
		name := strings.ReplaceAll(cmd.CommandPath(), " ", "-") + ".1"
		if _, ok := first[name]; !ok {
			t.Errorf("missing public command %s", cmd.CommandPath())
		}
		for _, child := range cmd.Commands() {
			visit(child)
		}
	}
	visit(root)
	for _, want := range []string{`\-\-limit`, `\-\-json`, "username", "anonymous", "404", "organizations"} {
		if !strings.Contains(first["ag-cli-user-following.1"], want) {
			t.Errorf("user following manual missing %q", want)
		}
	}
	for _, want := range []string{`\-\-path`, `\-\-comment\-id`, `\-\-all`, `\-\-json`, "exactly one", "never automatically retried"} {
		if !strings.Contains(first["ag-cli-pr-comment-refresh-position.1"], want) {
			t.Errorf("comment refresh manual missing %q", want)
		}
	}
	for _, want := range []string{`\-\-wiki`, `\-\-issue`, `\-\-security`, `\-\-merge\-request`, `\-\-fork`, `\-\-analysis`, `\-\-discussion`, `\-\-yes`, `\-\-json`, "code=1", "never automatically retried"} {
		if !strings.Contains(first["ag-cli-repo-module-edit.1"], want) {
			t.Errorf("module edit manual missing %q", want)
		}
	}
	for _, excluded := range []string{"ag-cli-auth-git-credential.1", "ag-cli-check-update.1", "ag-cli-completion.1"} {
		if _, ok := first[excluded]; ok {
			t.Errorf("included internal/deprecated/helper command %s", excluded)
		}
	}
	for _, representative := range []string{"ag-cli.1", "ag-cli-auth-login.1", "ag-cli-pr-create.1", "ag-cli-discussion-edit.1", "ag-cli-discussion-create.1", "ag-cli-discussion-delete.1"} {
		if _, ok := first[representative]; !ok {
			t.Errorf("missing %s", representative)
		}
	}
	for _, want := range []string{`\-\-body\-file`, "stdin", `\-\-category`, "PUT requests are never automatically"} {
		if !strings.Contains(first["ag-cli-discussion-edit.1"], want) {
			t.Errorf("discussion edit manual missing %q", want)
		}
	}
	for _, want := range []string{`\-\-comments`, `\-\-json`, "organization"} {
		if !strings.Contains(first["ag-cli-org-discussion-view.1"], want) {
			t.Errorf("organization discussion view manual missing %q", want)
		}
	}
	for _, want := range []string{`\-\-cla\-id`, `\-\-enforce\-check`, `\-\-yes`, "never automatically retried"} {
		if !strings.Contains(first["ag-cli-repo-cla-set.1"], want) {
			t.Errorf("CLA set manual missing %q", want)
		}
	}
	if strings.Contains(first["ag-cli-repo-cla-disable.1"], `\-\-enforce\-check`) {
		t.Fatal("disable manual exposes an enable-only option")
	}
	for _, want := range []string{`\-\-name`, `\-\-description`, `\-\-email`, `\-\-location`, `\-\-website`, `\-\-yes`, `\-\-json`, "html_url", "never automatically retried"} {
		if !strings.Contains(first["ag-cli-org-edit.1"], want) {
			t.Errorf("organization edit manual missing %q", want)
		}
	}
	for _, want := range []string{`\-\-name`, `\-\-description`, `\-\-visibility`, "public", "never automatically retried"} {
		if !strings.Contains(first["ag-cli-org-create.1"], want) {
			t.Errorf("organization create manual missing %q", want)
		}
	}
}

func TestInvalidInputs(t *testing.T) {
	for _, root := range []*cobra.Command{nil, {Use: "../escape"}, {Use: "root", Hidden: true}, {Use: "root", Deprecated: "old"}} {
		if _, err := mangen.Generate(root, mangen.Header{}); err == nil {
			t.Fatal("accepted invalid root")
		}
	}
	root := &cobra.Command{Use: "ag-cli"}
	for _, header := range []mangen.Header{{Date: "today"}, {Version: "\n.SH injection"}} {
		if _, err := mangen.Generate(root, header); err == nil {
			t.Fatal("accepted invalid header")
		}
	}
	parent := &cobra.Command{Use: "a"}
	parent.AddCommand(&cobra.Command{Use: "b"})
	root.AddCommand(parent, &cobra.Command{Use: "a-b"})
	if _, err := mangen.Generate(root, mangen.Header{}); err == nil {
		t.Fatal("accepted colliding filenames")
	}
}

func TestWriteAndCheck(t *testing.T) {
	pages, err := mangen.Generate(&cobra.Command{Use: "ag-cli"}, mangen.Header{})
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "man1")
	if err := mangen.Write(dir, pages, false); err != nil {
		t.Fatal(err)
	}
	if err := mangen.Write(dir, pages, true); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "ag-cli.1"), []byte("stale"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := mangen.Write(dir, pages, true); err == nil {
		t.Fatal("accepted changed manual")
	}
	if err := os.WriteFile(filepath.Join(dir, "old.1"), []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := mangen.Write(dir, pages, false); err == nil {
		t.Fatal("silently kept or deleted stale manual")
	}
	if err := mangen.Write(t.TempDir(), pages, true); err == nil {
		t.Fatal("accepted missing manual")
	}
}

func TestWriteRejectsInvalidFilenames(t *testing.T) {
	for _, mode := range []struct {
		name  string
		check bool
	}{{"write", false}, {"check", true}} {
		t.Run(mode.name, func(t *testing.T) {
			directory := t.TempDir()
			outside := filepath.Join(t.TempDir(), "outside.1")
			if err := os.WriteFile(outside, []byte("unchanged"), 0o600); err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"../escape.1", outside, filepath.Join("nested", "escape.1"), "manual.txt"} {
				err := mangen.Write(directory, []mangen.Page{{Name: name, Data: []byte("new")}}, mode.check)
				if err == nil {
					t.Fatalf("accepted invalid filename %q", name)
				}
			}
			data, err := os.ReadFile(outside)
			if err != nil || string(data) != "unchanged" {
				t.Fatalf("outside file = %q, error = %v", data, err)
			}
		})
	}
}

func TestWriteRejectsManualSymlinks(t *testing.T) {
	for _, mode := range []struct {
		name  string
		check bool
	}{{"write", false}, {"check", true}} {
		t.Run(mode.name, func(t *testing.T) {
			for _, location := range []string{"inside", "outside"} {
				t.Run(location, func(t *testing.T) {
					directory := t.TempDir()
					targetDir := directory
					if location == "outside" {
						targetDir = t.TempDir()
					}
					target := filepath.Join(targetDir, "target.txt")
					if err := os.WriteFile(target, []byte("unchanged"), 0o600); err != nil {
						t.Fatal(err)
					}
					if err := os.Symlink(target, filepath.Join(directory, "manual.1")); err != nil {
						t.Skipf("symlinks unavailable: %v", err)
					}
					// Matching content ensures check mode must reject the link itself.
					pages := []mangen.Page{{Name: "manual.1", Data: []byte("unchanged")}}
					if !mode.check {
						pages[0].Data = []byte("new")
					}
					if err := mangen.Write(directory, pages, mode.check); err == nil {
						t.Fatal("accepted manual symlink")
					}
					data, err := os.ReadFile(target)
					if err != nil || string(data) != "unchanged" {
						t.Fatalf("symlink target = %q, error = %v", data, err)
					}
				})
			}
		})
	}
}

func TestManParser(t *testing.T) {
	mandoc, err := exec.LookPath("mandoc")
	if err != nil {
		t.Skip("mandoc is not installed; CI installs it explicitly")
	}
	root, err := rootcmd.NewCmdRoot(&cmdutil.Factory{})
	if err != nil {
		t.Fatal(err)
	}
	for name, data := range pageMap(t, root) {
		cmd := exec.Command(mandoc, "-Tlint", "-Werror")
		cmd.Stdin = strings.NewReader(data)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("mandoc rejected %s: %v\n%s", name, err, output)
		}
	}
	cmd := exec.Command(mandoc, "-Tascii")
	cmd.Stdin = strings.NewReader(pageMap(t, root)["ag-cli-pr-create.1"])
	out, err := cmd.Output()
	if err != nil || !bytes.Contains(out, []byte("ag-cli pr create")) {
		t.Fatalf("render manual: %v", err)
	}
}

func TestManReadsTemporaryPrefix(t *testing.T) {
	man, err := exec.LookPath("man")
	if err != nil {
		t.Skip("man is not installed")
	}
	if _, err := exec.LookPath("mandoc"); err != nil {
		if _, err := exec.LookPath("groff"); err != nil {
			t.Skip("no manual formatter is installed")
		}
	}
	root, err := rootcmd.NewCmdRoot(&cmdutil.Factory{})
	if err != nil {
		t.Fatal(err)
	}
	pages, err := mangen.Generate(root, mangen.Header{})
	if err != nil {
		t.Fatal(err)
	}
	prefix := t.TempDir()
	manRoot := filepath.Join(prefix, "share", "man")
	if err := mangen.Write(filepath.Join(manRoot, "man1"), pages, false); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("MANPATH", manRoot)
	t.Setenv("MANPAGER", "cat")
	t.Setenv("PAGER", "cat")
	t.Setenv("MANOPT", "")
	for _, name := range []string{"ag-cli", "ag-cli-auth-login", "ag-cli-pr-create"} {
		cmd := exec.Command(man, "-P", "cat", "1", name)
		output, err := cmd.CombinedOutput()
		if err != nil || len(output) == 0 {
			t.Fatalf("read %s from temporary prefix: %v\n%s", name, err, output)
		}
	}
}
