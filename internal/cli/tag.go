package cli

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/spf13/cobra"

	"github.com/relicta-tech/relicta/v4/internal/domain/version"
	"github.com/relicta-tech/relicta/v4/internal/infrastructure/git"
)

var (
	tagCommit  string
	tagRemote  string
	tagBranch  string
	tagMessage string
	tagPush    bool
	tagDryRun  bool
)

func init() {
	tagCmd.Flags().StringVar(&tagCommit, "commit", "", "full sha of the reviewed, merged commit to tag (required)")
	tagCmd.Flags().StringVar(&tagRemote, "remote", "", "remote whose branch must have the commit as its tip (default: git.default_remote)")
	tagCmd.Flags().StringVar(&tagBranch, "branch", "main", "branch on the remote that must have the commit as its tip")
	tagCmd.Flags().StringVar(&tagMessage, "message", "", "tag message, kept as given (default: \"Release <tag>\")")
	tagCmd.Flags().BoolVar(&tagPush, "push", false, "push the tag (only that ref); the repository's pre-push hook runs")
	tagCmd.Flags().BoolVar(&tagDryRun, "dry-run", false, "check everything, create and push nothing")
	_ = tagCmd.MarkFlagRequired("commit")

	rootCmd.AddCommand(tagCmd)
}

var tagCmd = &cobra.Command{
	Use:   "tag <tag> --commit <sha>",
	Short: "Sign a tag on a reviewed, merged commit, and nothing else",
	Long: `Create a signed, annotated tag on a commit that is already merged, without
writing a changelog, committing, or moving HEAD.

For repositories that merge their changelog entry through a pull request and only
need the tag: the commit is named by its full sha, so the tag goes on exactly the
commit that was reviewed. Nothing in publish or release changes.

The tag is created with 'git tag -s', so git's own signing configuration applies
(gpg, ssh or x509). Afterwards 'git verify-tag' checks it. When this machine has
nothing to verify against (no allowed signers file, no public key), the result says
"signed, not verified here"; a signature git can check and rejects removes the tag.
If signing fails or is interrupted, no tag remains.

Refuses when:
  - the commit is not the tip of <remote>/<branch> right now: not merged, or
    something was merged after it;
  - the tag already exists, locally or on the remote;
  - the remote cannot be read (never treated as "the tag does not exist");
  - the tag is not <tag_prefix><semver>, or not newer than every existing tag with
    that prefix. This also refuses a patch on an older release line (v1.4.1 after
    v2.0.0); tag such a release by hand.

Prints a warning, without refusing, when CHANGELOG.md at the commit has no heading
for the version.

Nothing is pushed without --push. With --push only refs/tags/<tag> is pushed,
through 'git push' with the repository's hooks: a pre-push gate may run there, and
its failure refuses the push and keeps the local tag. After the push, the remote's
tag must be the same tag object as the local one.

Examples:
  relicta tag v1.4.0 --commit 3f2a91c0e8b4d7a6f1e2c3b4a5d6e7f8091a2b3c --dry-run
  relicta tag v1.4.0 --commit 3f2a91c0e8b4d7a6f1e2c3b4a5d6e7f8091a2b3c
  relicta tag v1.4.0 --commit 3f2a91c0e8b4d7a6f1e2c3b4a5d6e7f8091a2b3c --push`,
	Args: cobra.ExactArgs(1),
	RunE: runTag,
}

func runTag(cmd *cobra.Command, args []string) error {
	ctx := cmd.Context()
	tag := args[0]
	prefix, remote := tagDefaults()

	ver, err := releaseTagVersion(prefix, tag)
	if err != nil {
		return err
	}
	if err := validateTagCommitArgument(tagCommit); err != nil {
		return err
	}

	svc, err := git.NewService()
	if err != nil {
		return fmt.Errorf("open the repository: %w", err)
	}
	existing, err := svc.ReleaseTagNames(ctx, remote)
	if err != nil {
		return err
	}
	if err := requireNewerThanExistingTags(prefix, ver, existing); err != nil {
		return err
	}
	warnOnMissingChangelogEntry(ctx, svc, ver)

	message := tagMessage
	if message == "" {
		message = "Release " + tag
	}
	dry := dryRun || tagDryRun
	res, err := svc.CreateReleaseTag(ctx, git.ReleaseTagRequest{
		Remote: remote, Branch: tagBranch, Tag: tag, Commit: tagCommit,
		Message: message, Push: tagPush, DryRun: dry,
	})
	if err != nil {
		return err
	}

	printTagResult(tag, remote, dry, res)
	return nil
}

// validateTagCommitArgument refuses anything but a full object name before any other check
// reads the commit, so a short sha never gets as far as a changelog lookup.
func validateTagCommitArgument(commit string) error {
	if !git.IsFullObjectName(commit) {
		return fmt.Errorf("%q is not a full commit id: name the reviewed commit by its full sha", commit)
	}
	return nil
}

func tagDefaults() (prefix, remote string) {
	prefix, remote = "v", "origin"
	if cfg != nil {
		prefix = cfg.Versioning.TagPrefix
		if cfg.Git.DefaultRemote != "" {
			remote = cfg.Git.DefaultRemote
		}
	}
	if tagRemote != "" {
		remote = tagRemote
	}
	return prefix, remote
}

type fileAtCommitReader interface {
	FileAtCommit(ctx context.Context, commit, path string) (string, error)
}

func warnOnMissingChangelogEntry(ctx context.Context, svc fileAtCommitReader, ver version.SemanticVersion) {
	content, err := svc.FileAtCommit(ctx, tagCommit, "CHANGELOG.md")
	if err != nil {
		printWarning(fmt.Sprintf("CHANGELOG.md could not be read at the commit, so its entry for %s was not checked", ver))
		return
	}
	if !changelogHasEntry(content, ver.String()) {
		printWarning(fmt.Sprintf("CHANGELOG.md at the commit has no heading for %s", ver))
	}
}

// printTagResult reports the tag. The commit and tag object ids are printed outside the
// secret masker: they are validated hex object names, and the masker's pattern for 40-character
// secrets matches every sha-1, which would print "[REDACTED]" exactly where the operator needs
// to see which commit was tagged.
func printTagResult(tag, remote string, dry bool, res git.ReleaseTagResult) {
	if dry {
		printSuccess(fmt.Sprintf("dry run: every check passed; %s was not created", tag))
		printObjectID("commit", tagCommit)
		return
	}
	printSuccess(fmt.Sprintf("%s: %s", tag, res.Signature))
	printObjectID("commit", tagCommit)
	printObjectID("tag object", res.TagObject)
	if res.SignatureDetail != "" {
		fmt.Println("  " + strings.ReplaceAll(res.SignatureDetail, "\n", "\n  "))
	}
	if res.Pushed {
		printSuccess(fmt.Sprintf("pushed to %s; the remote holds the same tag object", remote))
		return
	}
	printInfo(fmt.Sprintf("not pushed; to push it: git push %s refs/tags/%s", remote, tag))
}

func printObjectID(label, id string) {
	if humanOutputSuppressed() || !git.IsFullObjectName(id) {
		return
	}
	fmt.Printf("  %-11s %s\n", label+":", id)
}

// releaseTagVersion reads the semantic version in a tag name with the configured prefix.
// Build metadata is refused: semver ignores it for ordering, so two tags could name one release.
func releaseTagVersion(prefix, tag string) (version.SemanticVersion, error) {
	if !strings.HasPrefix(tag, prefix) {
		return version.Zero, fmt.Errorf("tag %q does not start with the configured prefix %q", tag, prefix)
	}
	raw := strings.TrimPrefix(tag, prefix)
	if strings.Contains(raw, "+") {
		return version.Zero, fmt.Errorf("tag %q carries build metadata, which does not order releases", tag)
	}
	v, err := version.Parse(raw)
	if err != nil {
		return version.Zero, fmt.Errorf("tag %q is not %q followed by a semantic version: %w", tag, prefix, err)
	}
	return v, nil
}

// requireNewerThanExistingTags refuses a version that is not newer than every existing tag with
// the prefix. Tags that are not versions are ignored.
//
// This blocks a patch on an older release line by design (#449): it is the simplest rule that
// never lets the command tag backwards.
func requireNewerThanExistingTags(prefix string, v version.SemanticVersion, existing []string) error {
	for _, name := range existing {
		if name == prefix+v.String() {
			return fmt.Errorf("tag %s already exists", name)
		}
	}
	var highest version.SemanticVersion
	highestName := ""
	for _, name := range existing {
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		ev, err := version.Parse(strings.TrimPrefix(name, prefix))
		if err != nil {
			continue
		}
		if highestName == "" || ev.GreaterThan(highest) {
			highest, highestName = ev, name
		}
	}
	if highestName != "" && !v.GreaterThan(highest) {
		return fmt.Errorf("%s%s is not newer than the highest existing tag %s; this command does not "+
			"tag backwards or on an older release line", prefix, v, highestName)
	}
	return nil
}

// changelogHasEntry reports whether a Markdown changelog has a heading for the version:
// "## [1.2.0]", "## 1.2.0" or "## v1.2.0", followed by anything that is not part of a version.
func changelogHasEntry(content, ver string) bool {
	if content == "" || ver == "" {
		return false
	}
	pattern := `(?m)^#{1,6}\s+\[?v?` + regexp.QuoteMeta(ver) + `\]?(?:[\s(]|$)`
	return regexp.MustCompile(pattern).MatchString(content)
}
