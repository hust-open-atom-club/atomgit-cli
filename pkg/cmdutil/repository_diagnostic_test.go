package cmdutil

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"atomgit.com/hust-open-atom-club/atomgit-cli/internal/api"
)

func TestGitRepositoryDiagnosticSelection(t *testing.T) {
	for _, rule := range []string{"origin", "remote.pushDefault", "branch-upstream", "unique-remote"} {
		t.Run(rule, func(t *testing.T) {
			dir := t.TempDir()
			gitRun(t, dir, "init")
			name := "origin"
			if rule == "unique-remote" {
				name = "private-remote"
			}
			gitRun(t, dir, "remote", "add", name, "https://private-user:private-password@atomgit.com/private-owner/private-repo.git")
			if rule == "remote.pushDefault" {
				gitRun(t, dir, "config", "remote.pushDefault", name)
			}
			if rule == "branch-upstream" {
				branch := strings.TrimSpace(gitOutput(t, dir, "symbolic-ref", "--short", "HEAD"))
				gitRun(t, dir, "config", "branch."+branch+".remote", name)
			}
			var out bytes.Buffer
			ctx := api.WithDiagnostics(context.Background(), api.NewDiagnostics(&out))
			resolver := NewGitRepositoryResolverWithContext(dir, func() context.Context { return ctx })
			repository, err := resolver()
			if err != nil || repository.String() != "private-owner/private-repo" {
				t.Fatalf("repository=%v error=%v", repository, err)
			}
			if !strings.Contains(out.String(), `"source":"`+rule+`"`) {
				t.Fatalf("missing selection: %s", out.String())
			}
			if strings.Contains(out.String(), "private-") {
				t.Fatalf("leaked remote: %s", out.String())
			}
		})
	}
}
