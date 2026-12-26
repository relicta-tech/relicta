package git

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
)

// ReleaseTagRequest names the tag, the commit it goes on, and where that commit must be merged.
//
// Remote, Branch and Tag reach git as arguments. Each is checked before git sees it, and git is
// given full refs and "--" where it accepts them, so no value can be read as an option.
type ReleaseTagRequest struct {
	Remote  string
	Branch  string
	Tag     string
	Commit  string // the full object name; a short sha or a branch name is refused
	Message string // the tag message, passed to git on stdin
	Push    bool   // push the one tag ref; the repository's pre-push hook runs
	DryRun  bool   // check everything, create and push nothing
}

// SignatureCheck says what could be established about the new tag's signature.
type SignatureCheck int

const (
	// SignatureVerified means git verified the signature here.
	SignatureVerified SignatureCheck = iota + 1
	// SignatureNotVerifiedHere means the tag is signed, but git has nothing on this machine to
	// verify it against (no allowed signers file, no public key). A signature block alone is
	// not a verification, and is not reported as one.
	SignatureNotVerifiedHere
)

// String names the check for output.
func (c SignatureCheck) String() string {
	switch c {
	case SignatureVerified:
		return "signed and verified"
	case SignatureNotVerifiedHere:
		return "signed, not verified here"
	default:
		return "unknown"
	}
}

// ReleaseTagResult reports the tag that was created.
type ReleaseTagResult struct {
	TagObject       string // the tag object's id; empty for a dry run
	Signature       SignatureCheck
	SignatureDetail string // git's own words on the verification
	Pushed          bool
}

var fullObjectName = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

// IsFullObjectName reports whether s is a full, lower-case sha-1 or sha-256 object name.
func IsFullObjectName(s string) bool { return fullObjectName.MatchString(s) }

// CreateReleaseTag puts a signed, annotated tag on a commit that is already merged, and on
// nothing else: it writes no file, makes no commit and leaves HEAD where it is (#449).
//
// It refuses unless the commit is exactly the tip of Remote/Branch on the remote right now:
// merged, and nothing merged after it. It refuses when the tag exists locally or on the remote,
// and treats a remote it cannot read as a refusal, never as "the tag does not exist".
//
// The tag is created by `git tag -s`, so git's own signing configuration applies (gpg, ssh or
// x509). If signing fails, is interrupted, or produces a signature git can check and rejects,
// no tag is left behind.
//
// With Push, only refs/tags/<Tag> is pushed, through `git push` with the repository's hooks, so
// a pre-push gate runs there and its failure is a refusal. After the push, the remote's tag
// must be the same tag object as the local one.
func (s *ServiceImpl) CreateReleaseTag(ctx context.Context, req ReleaseTagRequest) (ReleaseTagResult, error) {
	root, err := s.GetRepositoryRoot(ctx)
	if err != nil {
		return ReleaseTagResult{}, err
	}
	if err := validateReleaseTagRequest(ctx, root, req); err != nil {
		return ReleaseTagResult{}, err
	}
	if err := checkReleaseTagPreconditions(ctx, root, req); err != nil {
		return ReleaseTagResult{}, err
	}
	if req.DryRun {
		return ReleaseTagResult{}, nil
	}

	res, err := createAndCheckSignedTag(ctx, root, req)
	if err != nil {
		return ReleaseTagResult{}, err
	}
	s.InvalidateRepoInfoCache()

	if req.Push {
		if err := pushReleaseTag(ctx, root, req, res.TagObject); err != nil {
			return res, err
		}
		res.Pushed = true
	}
	return res, nil
}

// validateReleaseTagRequest checks the request's own values before any network call.
func validateReleaseTagRequest(ctx context.Context, root string, req ReleaseTagRequest) error {
	for _, v := range []struct{ what, value string }{
		{"remote", req.Remote}, {"branch", req.Branch}, {"tag", req.Tag},
	} {
		if v.value == "" {
			return fmt.Errorf("the %s name is empty", v.what)
		}
		if strings.HasPrefix(v.value, "-") {
			return fmt.Errorf("the %s name %q must not start with '-'", v.what, v.value)
		}
	}
	if err := runGit(ctx, root, "check-ref-format", "refs/tags/"+req.Tag); err != nil {
		return fmt.Errorf("%q is not a valid tag name", req.Tag)
	}
	if err := runGit(ctx, root, "check-ref-format", "refs/heads/"+req.Branch); err != nil {
		return fmt.Errorf("%q is not a valid branch name", req.Branch)
	}
	if _, err := outputGit(ctx, root, "remote", "get-url", "--", req.Remote); err != nil {
		return fmt.Errorf("no remote named %q is configured", req.Remote)
	}

	if !fullObjectName.MatchString(req.Commit) {
		return fmt.Errorf("%q is not a full commit id: name the reviewed commit by its full sha", req.Commit)
	}
	kind, err := outputGit(ctx, root, "cat-file", "-t", req.Commit)
	if err != nil {
		return fmt.Errorf("commit %s is not in this repository; fetch it first: %w", req.Commit, err)
	}
	if strings.TrimSpace(kind) != "commit" {
		return fmt.Errorf("%s is not a commit (it is a %s)", req.Commit, strings.TrimSpace(kind))
	}
	return nil
}

// checkReleaseTagPreconditions asks the remote where the branch is and whether the tag exists,
// and checks the local tag namespace.
func checkReleaseTagPreconditions(ctx context.Context, root string, req ReleaseTagRequest) error {
	if err := requireCommitIsRemoteTip(ctx, root, req); err != nil {
		return err
	}
	if err := requireTagAbsentOnRemote(ctx, root, req); err != nil {
		return err
	}
	return requireTagAbsentLocally(ctx, root, req.Tag)
}

// remoteRefs lists the given refs on the remote. A remote that cannot be read is an error:
// an empty answer would be indistinguishable from "the ref does not exist".
func remoteRefs(ctx context.Context, root, remote string, refs ...string) (map[string]string, error) {
	args := append([]string{"ls-remote", "--", remote}, refs...)
	out, err := outputGit(ctx, root, args...)
	if err != nil {
		return nil, fmt.Errorf("could not read %s, so nothing about it can be checked: %w", remote, err)
	}
	found := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 {
			found[fields[1]] = fields[0]
		}
	}
	return found, nil
}

func requireCommitIsRemoteTip(ctx context.Context, root string, req ReleaseTagRequest) error {
	branchRef := "refs/heads/" + req.Branch
	refs, err := remoteRefs(ctx, root, req.Remote, branchRef)
	if err != nil {
		return err
	}
	tip, ok := refs[branchRef]
	if !ok {
		return fmt.Errorf("%s/%s does not exist on the remote", req.Remote, req.Branch)
	}
	if tip != req.Commit {
		return fmt.Errorf("%s is not the tip of %s/%s, which is %s now: tag only the commit "+
			"that is merged with nothing after it, or name the new tip after reviewing it",
			req.Commit, req.Remote, req.Branch, tip)
	}
	return nil
}

func requireTagAbsentOnRemote(ctx context.Context, root string, req ReleaseTagRequest) error {
	tagRef := "refs/tags/" + req.Tag
	refs, err := remoteRefs(ctx, root, req.Remote, tagRef)
	if err != nil {
		return err
	}
	if id, ok := refs[tagRef]; ok {
		return fmt.Errorf("tag %s already exists on %s (%s)", req.Tag, req.Remote, id)
	}
	return nil
}

// localTagID returns the local tag's object id, or "" when there is no such tag. Any other
// failure is an error, not an absence.
func localTagID(ctx context.Context, root, tag string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", "rev-parse", "--verify", "--quiet", "refs/tags/"+tag) // #nosec G204 -- validated tag name, full ref
	cmd.Dir = root
	cmd.Env = filteredGitEnv()
	out, err := cmd.Output()
	if err == nil {
		return strings.TrimSpace(string(out)), nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return "", nil
	}
	return "", fmt.Errorf("could not check for a local tag %s: %w", tag, err)
}

func requireTagAbsentLocally(ctx context.Context, root, tag string) error {
	id, err := localTagID(ctx, root, tag)
	if err != nil {
		return err
	}
	if id != "" {
		return fmt.Errorf("tag %s already exists in this repository (%s)", tag, id)
	}
	return nil
}

// createAndCheckSignedTag signs the tag and establishes what can be said about the signature.
//
// A failure removes only a tag this call made, by its object id. If git refuses because the tag
// already exists, another process created it after the existence check, and it is left alone.
func createAndCheckSignedTag(ctx context.Context, root string, req ReleaseTagRequest) (ReleaseTagResult, error) {
	if err := signTag(ctx, root, req); err != nil {
		if !errors.Is(err, errTagAlreadyExists) {
			// git writes the ref only after signing, but a git that was interrupted can still
			// leave one; remove it only if it is demonstrably the tag this call asked for.
			removeTagIfOurs(ctx, root, req)
		}
		return ReleaseTagResult{}, err
	}

	id, err := localTagID(ctx, root, req.Tag)
	if err != nil {
		return ReleaseTagResult{}, fmt.Errorf("git reported success but tag %s cannot be read: %w", req.Tag, err)
	}
	if id == "" {
		return ReleaseTagResult{}, fmt.Errorf("git reported success but tag %s is not there", req.Tag)
	}
	if err := requireSignedTagOn(ctx, root, req); err != nil {
		removeOwnTag(ctx, root, req.Tag, id)
		return ReleaseTagResult{}, err
	}
	check, detail, err := verifyTagSignature(ctx, root, req.Tag)
	if err != nil {
		removeOwnTag(ctx, root, req.Tag, id)
		return ReleaseTagResult{}, err
	}
	return ReleaseTagResult{TagObject: id, Signature: check, SignatureDetail: detail}, nil
}

// errTagAlreadyExists marks git's refusal to create a tag that exists.
var errTagAlreadyExists = errors.New("tag already exists")

func signTag(ctx context.Context, root string, req ReleaseTagRequest) error {
	var stderr strings.Builder
	// --cleanup=verbatim: with -F, git would otherwise strip lines starting with '#' and
	// collapse whitespace, and the tag would not carry the message that was given.
	cmd := exec.CommandContext(ctx, "git", "tag", "-s", "--cleanup=verbatim", "-F", "-", "--", req.Tag, req.Commit) // #nosec G204 -- validated tag name and full object id after "--"
	cmd.Dir = root
	cmd.Env = filteredGitEnv()
	cmd.Stdin = strings.NewReader(req.Message + "\n")
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if strings.Contains(msg, "already exists") {
			return fmt.Errorf("tag %s was created by someone else meanwhile, and is left alone: %w: %s",
				req.Tag, errTagAlreadyExists, msg)
		}
		return fmt.Errorf("git could not create the signed tag %s: %w: %s", req.Tag, err, msg)
	}
	return nil
}

// removeTagIfOurs removes a tag left by an interrupted `git tag` only when it points at the
// requested commit and carries the requested message; anything else is not this call's tag.
func removeTagIfOurs(ctx context.Context, root string, req ReleaseTagRequest) {
	ctx = context.WithoutCancel(ctx) // the request's context may be what failed
	id, err := localTagID(ctx, root, req.Tag)
	if err != nil || id == "" {
		return
	}
	body, err := outputGit(ctx, root, "cat-file", "tag", id)
	if err != nil {
		return
	}
	if strings.HasPrefix(body, "object "+req.Commit+"\n") && strings.Contains(body, "\n\n"+req.Message+"\n") {
		removeOwnTag(ctx, root, req.Tag, id)
	}
}

// removeOwnTag deletes refs/tags/<tag> only if it still holds the expected object id, so a tag
// that replaced it in the meantime stays.
func removeOwnTag(ctx context.Context, root, tag, expected string) {
	_ = runGit(context.WithoutCancel(ctx), root, "update-ref", "-d", "refs/tags/"+tag, expected)
}

// requireSignedTagOn checks that the new ref is an annotated tag on the named commit that
// carries a signature block. This is a shape check; verifyTagSignature does the verification.
func requireSignedTagOn(ctx context.Context, root string, req ReleaseTagRequest) error {
	ref := "refs/tags/" + req.Tag
	kind, err := outputGit(ctx, root, "cat-file", "-t", ref)
	if err != nil || strings.TrimSpace(kind) != "tag" {
		return fmt.Errorf("%s is not an annotated tag object", req.Tag)
	}
	target, err := outputGit(ctx, root, "rev-parse", ref+"^{commit}")
	if err != nil || strings.TrimSpace(target) != req.Commit {
		return fmt.Errorf("%s does not point at %s", req.Tag, req.Commit)
	}
	body, err := outputGit(ctx, root, "cat-file", "tag", ref)
	if err != nil || !strings.Contains(body, "-----BEGIN ") {
		return fmt.Errorf("%s carries no signature", req.Tag)
	}
	return nil
}

// verifyTagSignature runs `git verify-tag`. A failure is a refusal when git had what it needs
// to verify, and "signed, not verified here" when it did not: no allowed signers file for ssh,
// no public key for gpg or x509.
func verifyTagSignature(ctx context.Context, root, tag string) (SignatureCheck, string, error) {
	cmd := exec.CommandContext(ctx, "git", "verify-tag", "--raw", "--", tag) // #nosec G204 -- validated tag name after "--"
	cmd.Dir = root
	cmd.Env = filteredGitEnv()
	out, err := cmd.CombinedOutput()
	detail := strings.TrimSpace(string(out))
	if err == nil {
		return SignatureVerified, detail, nil
	}
	if cannotVerifyHere(detail) {
		return SignatureNotVerifiedHere, detail, nil
	}
	return 0, detail, fmt.Errorf("git can check the signature on %s and rejects it: %s", tag, detail)
}

// cannotVerifyHere recognizes git's and gpg's own statements that the material to verify is
// missing, as opposed to a signature that was checked and failed.
func cannotVerifyHere(detail string) bool {
	for _, marker := range []string{
		"gpg.ssh.allowedSignersFile needs to be configured", // ssh, no allowed signers
		"[GNUPG:] NO_PUBKEY",    // gpg, key not in the keyring
		"[GNUPG:] ERRSIG",       // gpg, could not check (usually the missing key)
		"Can't check signature", // gpg, human-readable form
	} {
		if strings.Contains(detail, marker) {
			return true
		}
	}
	return false
}

// pushReleaseTag pushes exactly refs/tags/<Tag>. It checks the branch tip again first, because
// the tag is pushed to say "this is main as reviewed", and runs the repository's hooks: never
// --no-verify. Afterwards the remote's tag must be the object created here.
func pushReleaseTag(ctx context.Context, root string, req ReleaseTagRequest, tagObject string) error {
	if err := requireCommitIsRemoteTip(ctx, root, req); err != nil {
		return fmt.Errorf("not pushed, the local tag stays (delete it with git tag -d %s): %w", req.Tag, err)
	}
	ref := "refs/tags/" + req.Tag
	if _, err := outputGit(ctx, root, "push", "--no-follow-tags", "--recurse-submodules=no", "--", req.Remote, ref+":"+ref); err != nil {
		return fmt.Errorf("pushing %s was refused (a pre-push gate may have run); the local tag "+
			"stays so the push can be retried: %w", req.Tag, err)
	}
	refs, err := remoteRefs(ctx, root, req.Remote, ref)
	if err != nil {
		return fmt.Errorf("pushed %s but could not confirm it: %w", req.Tag, err)
	}
	if got := refs[ref]; got != tagObject {
		return fmt.Errorf("pushed %s but %s holds %q, not the tag object %s created here",
			req.Tag, req.Remote, got, tagObject)
	}
	return nil
}

// ReleaseTagNames lists the tag names in this repository and on the remote, each once. A remote
// that cannot be read is an error, so a caller comparing versions never compares against a
// list that is silently missing the remote's tags.
func (s *ServiceImpl) ReleaseTagNames(ctx context.Context, remote string) ([]string, error) {
	if remote == "" || strings.HasPrefix(remote, "-") {
		return nil, fmt.Errorf("the remote name %q must not be empty or start with '-'", remote)
	}
	root, err := s.GetRepositoryRoot(ctx)
	if err != nil {
		return nil, err
	}
	local, err := outputGit(ctx, root, "for-each-ref", "--format=%(refname:strip=2)", "refs/tags/")
	if err != nil {
		return nil, fmt.Errorf("could not list local tags: %w", err)
	}
	remoteOut, err := outputGit(ctx, root, "ls-remote", "--tags", "--refs", "--", remote)
	if err != nil {
		return nil, fmt.Errorf("could not read the tags on %s: %w", remote, err)
	}

	seen := map[string]bool{}
	var names []string
	add := func(name string) {
		if name != "" && !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	for _, line := range strings.Split(local, "\n") {
		add(strings.TrimSpace(line))
	}
	for _, line := range strings.Split(remoteOut, "\n") {
		if fields := strings.Fields(line); len(fields) == 2 {
			add(strings.TrimPrefix(fields[1], "refs/tags/"))
		}
	}
	return names, nil
}

// FileAtCommit returns a file's content as committed at the given commit.
func (s *ServiceImpl) FileAtCommit(ctx context.Context, commit, path string) (string, error) {
	if !fullObjectName.MatchString(commit) {
		return "", fmt.Errorf("%q is not a full commit id", commit)
	}
	root, err := s.GetRepositoryRoot(ctx)
	if err != nil {
		return "", err
	}
	return outputGit(ctx, root, "cat-file", "blob", commit+":"+path)
}
