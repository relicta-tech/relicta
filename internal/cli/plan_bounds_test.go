package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	gogit "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/spf13/cobra"

	analysisfactory "github.com/relicta-tech/relicta/v4/internal/analysis/factory"
	"github.com/relicta-tech/relicta/v4/internal/application/recommendation"
	"github.com/relicta-tech/relicta/v4/internal/config"
	"github.com/relicta-tech/relicta/v4/internal/domain/version"
	gitinfra "github.com/relicta-tech/relicta/v4/internal/infrastructure/git"
	servicerelease "github.com/relicta-tech/relicta/v4/internal/service/release"
)

type planBoundsApp struct {
	commandTestApp
	analyzer *servicerelease.Analyzer
}

func (a planBoundsApp) ReleaseAnalyzer() *servicerelease.Analyzer { return a.analyzer }

func TestPlanExplicitBoundsAtTaggedHEAD(t *testing.T) {
	// A real disposable history: old tag -> docs -> fix -> optional current tag.
	// The same docs-only range must win over automatic tag-push detection.
	dir := t.TempDir()
	repo, err := gogit.PlainInit(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	wt, err := repo.Worktree()
	if err != nil {
		t.Fatal(err)
	}
	when := time.Unix(1700000000, 0)
	commit := func(message string) plumbing.Hash {
		t.Helper()
		when = when.Add(time.Second)
		if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte(message+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := wt.Add("README.md"); err != nil {
			t.Fatal(err)
		}
		hash, err := wt.Commit(message, &gogit.CommitOptions{Author: &object.Signature{Name: "Test", Email: "test@example.com", When: when}})
		if err != nil {
			t.Fatal(err)
		}
		return hash
	}
	base := commit("feat: initial release")
	if _, err := repo.CreateTag("v1.0.0", base, nil); err != nil {
		t.Fatal(err)
	}
	docs := commit("docs: update guide")
	head := commit("fix: correct example")

	oldCfg, oldDryRun, oldJSON := cfg, dryRun, outputJSON
	oldFrom, oldTo, oldNoAI := planFromRef, planToRef, planDisableAI
	oldAnalyze, oldReview := planAnalyze, planReview
	t.Cleanup(func() {
		cfg, dryRun, outputJSON = oldCfg, oldDryRun, oldJSON
		planFromRef, planToRef, planDisableAI = oldFrom, oldTo, oldNoAI
		planAnalyze, planReview = oldAnalyze, oldReview
	})
	cfg, dryRun, outputJSON = config.DefaultConfig(), true, true
	planDisableAI, planAnalyze, planReview = true, false, false

	type planResult struct {
		Mode        string `json:"mode"`
		NextVersion string `json:"next_version"`
		ReleaseType string `json:"release_type"`
		Summary     struct {
			Total int `json:"total"`
		} `json:"summary"`
		Recommendation *recommendation.Artifact `json:"recommendation"`
	}
	run := func(t *testing.T, args ...string) (planResult, error) {
		t.Helper()
		// Reopen the repository for each invocation, avoiding cached tag state.
		svc, err := gitinfra.NewService(gitinfra.WithRepoPath(dir))
		if err != nil {
			t.Fatal(err)
		}
		adapter := gitinfra.NewAdapter(svc)
		withStubContainerApp(t, planBoundsApp{
			commandTestApp: commandTestApp{gitRepo: adapter},
			analyzer:       servicerelease.NewAnalyzer(adapter, version.NewDefaultVersionCalculator(), analysisfactory.NewFactory(nil)),
		})
		cmd := &cobra.Command{Use: "plan", RunE: runPlan}
		cmd.Flags().StringVarP(&planFromRef, "from", "f", "", "")
		cmd.Flags().StringVarP(&planToRef, "to", "t", "HEAD", "")
		cmd.SetArgs(args)
		out := captureOutput(t, func() { err = cmd.Execute() })
		var result planResult
		if err == nil {
			if decodeErr := json.Unmarshal([]byte(out), &result); decodeErr != nil {
				t.Fatalf("invalid JSON: %v: %s", decodeErr, out)
			}
		}
		return result, err
	}
	assertRange := func(t *testing.T, args []string, from, to, releaseType string) {
		t.Helper()
		result, err := run(t, args...)
		if err != nil {
			t.Fatal(err)
		}
		if result.Mode == "tag-push" || result.ReleaseType != releaseType || result.Summary.Total != 1 {
			t.Fatalf("unexpected plan: %+v", result)
		}
		art := result.Recommendation
		if art == nil {
			t.Fatal("missing recommendation")
		}
		if art.Subject.BaseRef != from || art.Subject.HeadSHA != to {
			t.Fatalf("range = %s..%s, want %s..%s", art.Subject.BaseRef, art.Subject.HeadSHA, from, to)
		}
		// The artifact exposes abbreviated SHAs for individual changes.
		if len(art.Facts.Changes) != 1 || art.Facts.Changes[0].SHA != to[:7] {
			t.Fatalf("selected commits = %+v, want only %s", art.Facts.Changes, to)
		}
	}
	bounds := []string{"--from", base.String(), "--to", docs.String()}
	t.Run("untagged", func(t *testing.T) {
		assertRange(t, bounds, base.String(), docs.String(), "none")
	})
	if _, err := repo.CreateTag("v1.0.1", head, nil); err != nil {
		t.Fatal(err)
	}
	t.Run("tagged", func(t *testing.T) {
		assertRange(t, bounds, base.String(), docs.String(), "none")
	})
	t.Run("from only", func(t *testing.T) {
		assertRange(t, []string{"--from", docs.String()}, docs.String(), head.String(), "patch")
	})
	t.Run("explicit default to", func(t *testing.T) {
		// With the default baseline (the HEAD tag), HEAD..HEAD is empty.
		// Explicit --to HEAD must not be treated as an implicit tag-push.
		_, err := run(t, "--to", "HEAD")
		if err == nil || !strings.Contains(err.Error(), "no commits") {
			t.Fatalf("want no commits error, got %v", err)
		}
	})
	t.Run("implicit tag push", func(t *testing.T) {
		result, err := run(t)
		if err != nil {
			t.Fatal(err)
		}
		if result.Mode != "tag-push" || result.ReleaseType != "patch" || result.NextVersion != "1.0.1" || result.Summary.Total != 2 {
			t.Fatalf("unexpected implicit tag-push plan: %+v", result)
		}
	})
}
