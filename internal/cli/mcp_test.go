package cli

import (
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestResolveMCPServeTransport(t *testing.T) {
	origTransport := mcpServeTransport
	origPort := mcpServePort
	origAddress := mcpServeAddress
	defer func() {
		mcpServeTransport = origTransport
		mcpServePort = origPort
		mcpServeAddress = origAddress
	}()

	tests := []struct {
		name      string
		transport string
		port      string
		address   string
		wantTrans string
		wantAddr  string
		wantErr   bool
	}{
		{name: "default stdio", wantTrans: "stdio"},
		{name: "http explicit", transport: "http", wantTrans: "http", wantAddr: ":8080"},
		{name: "http with port", transport: "http", port: "9090", wantTrans: "http", wantAddr: ":9090"},
		{name: "http with address", transport: "http", address: "127.0.0.1:8081", wantTrans: "http", wantAddr: "127.0.0.1:8081"},
		{name: "port implies http", port: "8080", wantTrans: "http", wantAddr: ":8080"},
		{name: "invalid transport", transport: "grpc", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mcpServeTransport = tt.transport
			mcpServePort = tt.port
			mcpServeAddress = tt.address

			gotTransport, gotAddress, err := resolveMCPServeTransport()
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if gotTransport != tt.wantTrans {
				t.Fatalf("transport = %q, want %q", gotTransport, tt.wantTrans)
			}
			if gotAddress != tt.wantAddr {
				t.Fatalf("address = %q, want %q", gotAddress, tt.wantAddr)
			}
		})
	}
}

// A dry-run server must refuse before opening persistent release or governance
// stores. Exercise the actual inherited flag in a separate process, with no
// remotes, credentials, or shared CLI globals.
func TestMCPServeDryRunDoesNotPersist(t *testing.T) {
	const child = "RELICTA_TEST_MCP_DRY_RUN_CHILD"
	if os.Getenv(child) == "1" {
		rootCmd.SetArgs([]string{"mcp", "serve", "--dry-run"})
		err := ExecuteContext(t.Context())
		if err == nil || !strings.Contains(err.Error(), "mcp serve does not support --dry-run") {
			t.Fatalf("expected explicit dry-run refusal, got %v", err)
		}
		return
	}

	repo := t.TempDir()
	home := t.TempDir()
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + home,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com",
	}
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir, cmd.Env = repo, env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return string(out)
	}
	git("init", "-q", "-b", "main")
	writeFile(t, filepath.Join(repo, ".relicta.yaml"), `plugins: []
ai:
  enabled: false
governance:
  enabled: true
  memory_enabled: true
mnemos:
  enabled: false
chronos:
  enabled: false
`)
	writeFile(t, filepath.Join(repo, "README.md"), "# Test project\n")
	git("add", ".")
	git("commit", "-q", "-m", "chore: initial commit")
	git("tag", "v1.0.0")
	writeFile(t, filepath.Join(repo, "README.md"), "# Test project\nNew feature\n")
	git("add", ".")
	git("commit", "-q", "-m", "feat: add feature")

	// Include ignored/untracked files and empty directories, not just git status.
	// Git refs (including HEAD) are captured separately.
	snapshot := func() map[string]string {
		t.Helper()
		files := make(map[string]string)
		err := filepath.WalkDir(repo, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if path == filepath.Join(repo, ".git") {
				return filepath.SkipDir
			}
			if d.IsDir() {
				files[path] = "directory"
				return nil
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			files[path] = "file:" + string(data)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return files
	}
	before := snapshot()
	refsBefore := git("show-ref", "--head")
	headBefore := git("symbolic-ref", "HEAD")

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, binary, "-test.run=^TestMCPServeDryRunDoesNotPersist$")
	cmd.Dir = repo
	cmd.Env = append([]string(nil), env...)
	cmd.Env = append(cmd.Env, child+"=1")
	// No stdin: if a regression starts the stdio server, it receives EOF.
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Errorf("dry-run refusal: %v\n%s", err, out)
	}
	if after := snapshot(); !reflect.DeepEqual(before, after) {
		t.Errorf("repository filesystem changed during dry-run: before=%v after=%v", before, after)
	}
	if after := git("show-ref", "--head"); after != refsBefore {
		t.Errorf("git refs changed during dry-run: before=%q after=%q", refsBefore, after)
	}
	if after := git("symbolic-ref", "HEAD"); after != headBefore {
		t.Errorf("git HEAD changed during dry-run: before=%q after=%q", headBefore, after)
	}
}
