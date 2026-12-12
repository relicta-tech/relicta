package differential

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/relicta-tech/relicta/v4/internal/application/recommendation"
)

// TestPlanExplicitUpperRevisionParity exercises the real CLI and MCP tool (not
// just the shared analyzer). The fix after the requested range must not turn a
// docs-only recommendation into a patch. No Docker or remote service is needed.
func TestPlanExplicitUpperRevisionParity(t *testing.T) {
	parent := t.TempDir()
	repo, home := filepath.Join(parent, "repo"), filepath.Join(parent, "home")
	require.NoError(t, os.MkdirAll(repo, 0o755))
	require.NoError(t, os.MkdirAll(home, 0o755))
	env := []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + home,
		"XDG_CONFIG_HOME=" + filepath.Join(home, ".config"), "TZ=UTC", "NO_COLOR=1",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
	}
	initRepo(t, repo, env)
	mustGit(t, repo, env, "tag", "v1.0.0")
	sha := func() string {
		cmd := exec.Command("git", "rev-parse", "HEAD")
		cmd.Dir, cmd.Env = repo, env
		out, err := cmd.Output()
		require.NoError(t, err)
		return strings.TrimSpace(string(out))
	}
	from := sha()
	commitFixture(t, repo, env, fixtureCommit{"2026-01-03T00:00:00+00:00", "README.md", "# Documentation\n", "docs: update documentation"})
	to := sha()
	commitFixture(t, repo, env, fixtureCommit{"2026-01-04T00:00:00+00:00", "alpha.go", "package fixture\n\nfunc Alpha() string { return \"fixed\" }\n", "fix: correct alpha handling"})
	require.NotEqual(t, to, sha())
	require.NoError(t, os.WriteFile(filepath.Join(repo, ".relicta.yaml"), []byte(sharedConfig+"persistence:\n  backend: file\n  file_path: .relicta/events\n"), 0o600))

	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cli := exec.CommandContext(ctx, relictaBin, "plan", "--from", from, "--to", to, "--no-ai", "--json", "--dry-run")
	cli.Dir, cli.Env = repo, env
	stdout, err := cli.Output()
	require.NoError(t, err)
	var cliPlan struct {
		ReleaseType string `json:"release_type"`
		Summary     struct {
			Total int `json:"total"`
		} `json:"summary"`
		Recommendation *recommendation.Artifact `json:"recommendation"`
	}
	require.NoError(t, json.Unmarshal(stdout, &cliPlan))
	require.NotNil(t, cliPlan.Recommendation)

	// Keep the server alive until the call completes. Stdio MCP is newline-
	// delimited JSON-RPC; each call waits for its matching response ID.
	server := exec.CommandContext(ctx, relictaBin, "mcp", "serve", "--transport", "stdio")
	server.Dir, server.Env = repo, env
	server.Stderr = os.Stderr
	in, err := server.StdinPipe()
	require.NoError(t, err)
	out, err := server.StdoutPipe()
	require.NoError(t, err)
	require.NoError(t, server.Start())
	defer func() {
		cancel()
		_ = in.Close()
		_ = server.Wait()
	}()
	enc, dec := json.NewEncoder(in), json.NewDecoder(out)
	call := func(id int, method string, params any) json.RawMessage {
		t.Helper()
		require.NoError(t, enc.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}))
		for {
			var response struct {
				ID     int             `json:"id"`
				Result json.RawMessage `json:"result"`
				Error  json.RawMessage `json:"error"`
			}
			require.NoError(t, dec.Decode(&response))
			if response.ID != id {
				continue // e.g. a progress notification
			}
			require.Empty(t, response.Error, "%s", response.Error)
			return response.Result
		}
	}
	call(1, "initialize", map[string]any{
		"protocolVersion": "2025-11-25", "capabilities": map[string]any{},
		"clientInfo": map[string]string{"name": "plan-range-fixture", "version": "1.0.0"},
	})
	require.NoError(t, enc.Encode(map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"}))
	result := call(2, "tools/call", map[string]any{
		"name": "relicta_plan", "arguments": map[string]any{"from": from, "to": to, "no_ai": true, "analyze": true},
	})
	var mcpResult struct {
		IsError bool `json:"isError"`
		Plan    struct {
			CommitCount int    `json:"commit_count"`
			ReleaseType string `json:"release_type"`
			HasFixes    bool   `json:"has_fixes"`
			Commits     []struct {
				SHA  string `json:"sha"`
				Type string `json:"type"`
			} `json:"commits"`
			Recommendation *recommendation.Artifact `json:"recommendation"`
		} `json:"structuredContent"`
	}
	require.NoError(t, json.Unmarshal(result, &mcpResult))
	require.False(t, mcpResult.IsError, "%s", result)
	require.NotNil(t, mcpResult.Plan.Recommendation, "%s", result)
	require.Equal(t, 1, mcpResult.Plan.CommitCount)
	require.Equal(t, "none", mcpResult.Plan.ReleaseType)
	require.False(t, mcpResult.Plan.HasFixes)
	require.Equal(t, cliPlan.Summary.Total, mcpResult.Plan.CommitCount)
	require.Equal(t, cliPlan.ReleaseType, mcpResult.Plan.ReleaseType)
	require.Len(t, mcpResult.Plan.Commits, 1)
	require.Equal(t, to, mcpResult.Plan.Commits[0].SHA)
	require.Equal(t, "docs", mcpResult.Plan.Commits[0].Type)
	for _, artifact := range []*recommendation.Artifact{cliPlan.Recommendation, mcpResult.Plan.Recommendation} {
		require.Equal(t, from, artifact.Subject.BaseRef)
		require.Equal(t, to, artifact.Subject.HeadSHA)
		require.Equal(t, "none", artifact.Facts.ReleaseType)
		require.Equal(t, 1, artifact.Facts.CommitCount)
		require.Len(t, artifact.Facts.Changes, 1)
		require.Equal(t, to[:7], artifact.Facts.Changes[0].SHA)
		require.Equal(t, "docs", artifact.Facts.Changes[0].Type)
	}
	require.Equal(t, cliPlan.Recommendation.Facts, mcpResult.Plan.Recommendation.Facts)
}
