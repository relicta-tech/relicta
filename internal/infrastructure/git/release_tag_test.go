package git

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// CreateReleaseTag tags a commit that is already reviewed and merged, and nothing else: no
// changelog, no commit, no HEAD. Before it, relicta could only tag at the end of publish, after
// committing its own changelog, so repositories that merge their changelog through a pull
// request tagged by hand, outside every check relicta has (#449).
//
// The tests run against real repositories with a bare remote, and sign with an ssh key made in
// the test, because the point of the command is what git itself does with the tag.

type tagFixture struct {
	remote, work string
	keyDir       string
	tip          string
	run          func(dir string, args ...string)
	out          func(dir string, args ...string) (string, error)
}

func newTagFixture(t *testing.T) *tagFixture {
	t.Helper()
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("ssh-keygen not found: the signed-tag tests sign with an ssh key")
	}

	// The code under test passes HOME to git; an isolated HOME keeps the developer's own
	// ~/.gitconfig (signing keys, hooks, tag.gpgSign) out of the result.
	home := t.TempDir()
	t.Setenv("HOME", home)

	remote, work, runIn := remoteAndClone(t)
	f := &tagFixture{remote: remote, work: work, run: runIn, keyDir: t.TempDir()}
	f.out = func(dir string, args ...string) (string, error) {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
		b, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(b)), err
	}

	key := filepath.Join(f.keyDir, "signing")
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "test", "-f", key).CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v\n%s", err, out)
	}
	runIn(work, "config", "user.name", "Test")
	runIn(work, "config", "user.email", "test@example.com")
	runIn(work, "config", "gpg.format", "ssh")
	runIn(work, "config", "user.signingkey", key)

	f.tip = f.must(t, work, "rev-parse", "HEAD")
	return f
}

func (f *tagFixture) must(t *testing.T, dir string, args ...string) string {
	t.Helper()
	s, err := f.out(dir, args...)
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, s)
	}
	return s
}

// trustOwnKey makes the signing key verifiable here, as a maintainer's allowed signers file does.
func (f *tagFixture) trustOwnKey(t *testing.T) {
	t.Helper()
	pub, err := os.ReadFile(filepath.Join(f.keyDir, "signing.pub"))
	if err != nil {
		t.Fatalf("read pub: %v", err)
	}
	allowed := filepath.Join(f.keyDir, "allowed_signers")
	if err := os.WriteFile(allowed, []byte("test@example.com "+string(pub)), 0o600); err != nil {
		t.Fatalf("write allowed signers: %v", err)
	}
	f.run(f.work, "config", "gpg.ssh.allowedSignersFile", allowed)
}

func (f *tagFixture) service(t *testing.T) *ServiceImpl {
	t.Helper()
	svc, err := NewService(WithRepoPath(f.work))
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	return svc
}

func (f *tagFixture) request(tag string) ReleaseTagRequest {
	return ReleaseTagRequest{Remote: "origin", Branch: "main", Tag: tag, Commit: f.tip, Message: "Release " + tag}
}

func (f *tagFixture) localTagExists(t *testing.T, tag string) bool {
	t.Helper()
	_, err := f.out(f.work, "rev-parse", "--verify", "--quiet", "refs/tags/"+tag)
	return err == nil
}

func (f *tagFixture) remoteTag(t *testing.T, tag string) string {
	t.Helper()
	s := f.must(t, f.work, "ls-remote", "--", "origin", "refs/tags/"+tag)
	if s == "" {
		return ""
	}
	return strings.Fields(s)[0]
}

func TestCreateReleaseTag_SignsTheNamedCommitAndVerifies(t *testing.T) {
	f := newTagFixture(t)
	f.trustOwnKey(t)
	head := f.must(t, f.work, "rev-parse", "HEAD")

	res, err := f.service(t).CreateReleaseTag(context.Background(), f.request("v1.0.0"))
	if err != nil {
		t.Fatalf("CreateReleaseTag: %v", err)
	}

	if got := f.must(t, f.work, "cat-file", "-t", "refs/tags/v1.0.0"); got != "tag" {
		t.Fatalf("tag object type = %q, want an annotated tag", got)
	}
	if got := f.must(t, f.work, "rev-parse", "refs/tags/v1.0.0^{commit}"); got != f.tip {
		t.Fatalf("tag points at %s, want %s", got, f.tip)
	}
	if res.TagObject != f.must(t, f.work, "rev-parse", "refs/tags/v1.0.0") {
		t.Fatalf("result names tag object %s, not the one created", res.TagObject)
	}
	if res.Signature != SignatureVerified {
		t.Fatalf("signature = %v (%s), want verified", res.Signature, res.SignatureDetail)
	}
	if res.Pushed {
		t.Fatal("pushed without being asked")
	}
	if f.remoteTag(t, "v1.0.0") != "" {
		t.Fatal("the remote has the tag although --push was not given")
	}
	if got := f.must(t, f.work, "rev-parse", "HEAD"); got != head {
		t.Fatalf("HEAD moved from %s to %s: tagging must not commit", head, got)
	}
	if st := f.must(t, f.work, "status", "--porcelain"); st != "" {
		t.Fatalf("working tree changed:\n%s", st)
	}
}

func TestCreateReleaseTag_SignedButNotVerifiableHereSaysSo(t *testing.T) {
	f := newTagFixture(t) // no allowed signers file: git cannot verify an ssh signature

	res, err := f.service(t).CreateReleaseTag(context.Background(), f.request("v1.0.0"))
	if err != nil {
		t.Fatalf("CreateReleaseTag: %v", err)
	}
	if res.Signature != SignatureNotVerifiedHere {
		t.Fatalf("signature = %v, want signed-not-verified-here", res.Signature)
	}
	if !strings.Contains(res.SignatureDetail, "allowedSignersFile") {
		t.Fatalf("detail should say why git cannot verify, got %q", res.SignatureDetail)
	}
	if !f.localTagExists(t, "v1.0.0") {
		t.Fatal("a signed tag that cannot be verified here is still a signed tag; it must remain")
	}
}

func TestCreateReleaseTag_VerifiableButWrongSignerRefusesAndRemovesTag(t *testing.T) {
	f := newTagFixture(t)
	// Allowed signers name a different key: git can verify, and the verification fails.
	other := filepath.Join(f.keyDir, "other")
	if out, err := exec.Command("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", other).CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen: %v\n%s", err, out)
	}
	pub, _ := os.ReadFile(other + ".pub")
	allowed := filepath.Join(f.keyDir, "allowed_signers")
	_ = os.WriteFile(allowed, []byte("test@example.com "+string(pub)), 0o600)
	f.run(f.work, "config", "gpg.ssh.allowedSignersFile", allowed)

	_, err := f.service(t).CreateReleaseTag(context.Background(), f.request("v1.0.0"))
	if err == nil {
		t.Fatal("a signature git can check and rejects must refuse the tag")
	}
	if f.localTagExists(t, "v1.0.0") {
		t.Fatal("the rejected tag was left behind")
	}
}

func TestCreateReleaseTag_Refusals(t *testing.T) {
	tests := []struct {
		name    string
		prepare func(t *testing.T, f *tagFixture, req *ReleaseTagRequest)
		wantMsg string
	}{
		{"short sha", func(t *testing.T, f *tagFixture, r *ReleaseTagRequest) { r.Commit = f.tip[:12] }, "full commit"},
		{"branch name instead of sha", func(t *testing.T, f *tagFixture, r *ReleaseTagRequest) { r.Commit = "main" }, "full commit"},
		{"not a commit object", func(t *testing.T, f *tagFixture, r *ReleaseTagRequest) {
			r.Commit = f.must(t, f.work, "rev-parse", "HEAD^{tree}")
		}, "not a commit"},
		{"tag with leading dash", func(t *testing.T, f *tagFixture, r *ReleaseTagRequest) { r.Tag = "-dv1.0.0" }, "must not start with '-'"},
		{"remote with leading dash", func(t *testing.T, f *tagFixture, r *ReleaseTagRequest) { r.Remote = "--upload-pack=x" }, "must not start with '-'"},
		{"branch with leading dash", func(t *testing.T, f *tagFixture, r *ReleaseTagRequest) { r.Branch = "-main" }, "must not start with '-'"},
		{"invalid tag name", func(t *testing.T, f *tagFixture, r *ReleaseTagRequest) { r.Tag = "v1..0" }, "not a valid tag name"},
		{"unknown remote", func(t *testing.T, f *tagFixture, r *ReleaseTagRequest) { r.Remote = "upstream" }, "upstream"},
		{"commit is merged but not the tip", func(t *testing.T, f *tagFixture, r *ReleaseTagRequest) {
			commitIn(t, f.run, f.work, "next.txt", "n\n", "feat: next")
			f.run(f.work, "push", "-q", "origin", "main")
		}, "tip of origin/main"},
		{"main moved after the commit was named", func(t *testing.T, f *tagFixture, r *ReleaseTagRequest) {
			pushFromElsewhere(t, f.remote, f.run)
		}, "tip of origin/main"},
		{"commit not on the remote", func(t *testing.T, f *tagFixture, r *ReleaseTagRequest) {
			commitIn(t, f.run, f.work, "local.txt", "l\n", "feat: local only")
			r.Commit = f.must(t, f.work, "rev-parse", "HEAD")
		}, "tip of origin/main"},
		{"branch missing on the remote", func(t *testing.T, f *tagFixture, r *ReleaseTagRequest) { r.Branch = "release" }, "origin/release"},
		{"tag exists locally", func(t *testing.T, f *tagFixture, r *ReleaseTagRequest) {
			f.run(f.work, "tag", "v1.0.0")
		}, "already exists"},
		{"tag exists on the remote", func(t *testing.T, f *tagFixture, r *ReleaseTagRequest) {
			f.run(f.work, "tag", "v1.0.0")
			f.run(f.work, "push", "-q", "origin", "refs/tags/v1.0.0")
			f.run(f.work, "tag", "-d", "v1.0.0")
		}, "already exists on origin"},
		{"remote unreachable", func(t *testing.T, f *tagFixture, r *ReleaseTagRequest) {
			f.run(f.work, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "gone.git"))
		}, "could not read"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newTagFixture(t)
			req := f.request("v1.0.0")
			tt.prepare(t, f, &req)
			hadTag := f.localTagExists(t, req.Tag)

			_, err := f.service(t).CreateReleaseTag(context.Background(), req)
			if err == nil {
				t.Fatal("expected a refusal")
			}
			if !strings.Contains(err.Error(), tt.wantMsg) {
				t.Fatalf("error %q should contain %q", err, tt.wantMsg)
			}
			if !hadTag && f.localTagExists(t, req.Tag) {
				t.Fatal("a refused request left a local tag")
			}
		})
	}
}

func TestCreateReleaseTag_SigningFailsLeavesNoTag(t *testing.T) {
	f := newTagFixture(t)
	f.run(f.work, "config", "user.signingkey", filepath.Join(f.keyDir, "missing"))

	_, err := f.service(t).CreateReleaseTag(context.Background(), f.request("v1.0.0"))
	if err == nil {
		t.Fatal("expected signing to fail")
	}
	if f.localTagExists(t, "v1.0.0") {
		t.Fatal("a failed signing left a tag")
	}
}

func TestCreateReleaseTag_InterruptedSigningLeavesNoTag(t *testing.T) {
	f := newTagFixture(t)
	// A signer that hangs, standing in for a passphrase prompt nobody answers.
	slow := filepath.Join(f.keyDir, "slow-ssh-keygen")
	script := "#!/bin/sh\nsleep 30\n"
	if err := os.WriteFile(slow, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	f.run(f.work, "config", "gpg.ssh.program", slow)

	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	_, err := f.service(t).CreateReleaseTag(ctx, f.request("v1.0.0"))
	if err == nil {
		t.Fatal("expected the interrupted signing to fail")
	}
	if f.localTagExists(t, "v1.0.0") {
		t.Fatal("an interrupted signing left a tag")
	}
}

func TestCreateReleaseTag_DryRunChangesNothing(t *testing.T) {
	f := newTagFixture(t)
	req := f.request("v1.0.0")
	req.DryRun = true
	req.Push = true

	res, err := f.service(t).CreateReleaseTag(context.Background(), req)
	if err != nil {
		t.Fatalf("dry run: %v", err)
	}
	if res.Pushed || f.localTagExists(t, "v1.0.0") || f.remoteTag(t, "v1.0.0") != "" {
		t.Fatal("a dry run created or pushed a tag")
	}
}

func TestCreateReleaseTag_PushSendsExactlyThatTag(t *testing.T) {
	f := newTagFixture(t)
	f.trustOwnKey(t)
	branchesBefore := f.must(t, f.work, "ls-remote", "--heads", "origin")
	req := f.request("v1.0.0")
	req.Push = true

	res, err := f.service(t).CreateReleaseTag(context.Background(), req)
	if err != nil {
		t.Fatalf("CreateReleaseTag: %v", err)
	}
	if !res.Pushed {
		t.Fatal("result does not report the push")
	}
	local := f.must(t, f.work, "rev-parse", "refs/tags/v1.0.0")
	if remote := f.remoteTag(t, "v1.0.0"); remote != local {
		t.Fatalf("remote tag object %s, local %s", remote, local)
	}
	if got := f.must(t, f.work, "ls-remote", "--heads", "origin"); got != branchesBefore {
		t.Fatalf("branches on the remote changed:\nbefore %s\nafter  %s", branchesBefore, got)
	}
	if tags := f.must(t, f.work, "ls-remote", "--tags", "--refs", "origin"); strings.Count(tags, "\n") != 0 {
		t.Fatalf("more than one tag on the remote:\n%s", tags)
	}
}

func TestCreateReleaseTag_PrePushHookRunsAndItsFailureRefuses(t *testing.T) {
	f := newTagFixture(t)
	marker := filepath.Join(f.keyDir, "hook-ran")
	hook := filepath.Join(f.work, ".git", "hooks", "pre-push")
	script := "#!/bin/sh\ntouch '" + marker + "'\necho 'gate says no' >&2\nexit 1\n"
	if err := os.WriteFile(hook, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	req := f.request("v1.0.0")
	req.Push = true

	_, err := f.service(t).CreateReleaseTag(context.Background(), req)
	if err == nil {
		t.Fatal("a failing pre-push hook must refuse the push")
	}
	if _, statErr := os.Stat(marker); errors.Is(statErr, os.ErrNotExist) {
		t.Fatal("the pre-push hook did not run: the push must never skip it")
	}
	if !strings.Contains(err.Error(), "gate says no") {
		t.Fatalf("the hook's own words should reach the operator, got %q", err)
	}
	if f.remoteTag(t, "v1.0.0") != "" {
		t.Fatal("the tag reached the remote despite the hook")
	}
	if !f.localTagExists(t, "v1.0.0") {
		t.Fatal("the local tag should stay, so the push can be retried after the gate is fixed")
	}
}

func TestReleaseTagNames_LocalAndRemote(t *testing.T) {
	f := newTagFixture(t)
	f.run(f.work, "tag", "v1.0.0")
	f.run(f.work, "push", "-q", "origin", "refs/tags/v1.0.0")
	f.run(f.work, "tag", "v1.1.0") // local only
	pushFromElsewhere(t, f.remote, f.run)
	other := filepath.Join(t.TempDir(), "other2")
	f.run(filepath.Dir(other), "clone", "-q", f.remote, other)
	f.run(other, "tag", "v2.0.0") // remote only
	f.run(other, "push", "-q", "origin", "refs/tags/v2.0.0")

	names, err := f.service(t).ReleaseTagNames(context.Background(), "origin")
	if err != nil {
		t.Fatalf("ReleaseTagNames: %v", err)
	}
	got := strings.Join(names, ",")
	for _, want := range []string{"v1.0.0", "v1.1.0", "v2.0.0"} {
		if !strings.Contains(got, want) {
			t.Fatalf("names %v miss %s", names, want)
		}
	}
	if strings.Count(got, "v1.0.0") != 1 {
		t.Fatalf("a tag both local and remote should appear once: %v", names)
	}
}

func TestReleaseTagNames_UnreadableRemoteIsAnError(t *testing.T) {
	f := newTagFixture(t)
	f.run(f.work, "remote", "set-url", "origin", filepath.Join(t.TempDir(), "gone.git"))

	if _, err := f.service(t).ReleaseTagNames(context.Background(), "origin"); err == nil {
		t.Fatal("an unreadable remote must not look like a remote without tags")
	}
}

func TestFileAtCommit(t *testing.T) {
	f := newTagFixture(t)
	commitIn(t, f.run, f.work, "CHANGELOG.md", "## [1.0.0]\n", "docs: changelog")
	sha := f.must(t, f.work, "rev-parse", "HEAD")
	svc := f.service(t)

	got, err := svc.FileAtCommit(context.Background(), sha, "CHANGELOG.md")
	if err != nil || got != "## [1.0.0]\n" {
		t.Fatalf("FileAtCommit = %q, %v", got, err)
	}
	if _, err := svc.FileAtCommit(context.Background(), f.tip, "CHANGELOG.md"); err == nil {
		t.Fatal("a file missing at that commit should be an error")
	}
}

// push.followTags makes `git push <ref>` also push every annotated tag reachable from what it
// pushes. Set globally, it would turn "push exactly this tag" into "push this tag and others".
func TestCreateReleaseTag_PushIgnoresFollowTags(t *testing.T) {
	f := newTagFixture(t)
	f.run(f.work, "config", "push.followTags", "true")
	f.run(f.work, "tag", "-a", "-m", "an older local tag", "v0.1.0", f.tip)
	req := f.request("v1.0.0")
	req.Push = true

	if _, err := f.service(t).CreateReleaseTag(context.Background(), req); err != nil {
		t.Fatalf("CreateReleaseTag: %v", err)
	}
	if f.remoteTag(t, "v0.1.0") != "" {
		t.Fatal("pushing v1.0.0 also pushed the unrelated annotated tag v0.1.0")
	}
	if f.remoteTag(t, "v1.0.0") == "" {
		t.Fatal("v1.0.0 was not pushed")
	}
}

// A tag that appeared between the existence check and `git tag` belongs to someone else, and
// the failure that follows must not remove it.
func TestCreateAndCheckSignedTag_LeavesATagItDidNotMake(t *testing.T) {
	f := newTagFixture(t)
	f.run(f.work, "tag", "-a", "-m", "made by someone else", "v1.0.0", f.tip)
	before := f.must(t, f.work, "rev-parse", "refs/tags/v1.0.0")

	_, err := createAndCheckSignedTag(context.Background(), f.work, f.request("v1.0.0"))
	if err == nil {
		t.Fatal("expected git to refuse an existing tag")
	}
	if !f.localTagExists(t, "v1.0.0") {
		t.Fatal("the other process's tag was deleted")
	}
	if after := f.must(t, f.work, "rev-parse", "refs/tags/v1.0.0"); after != before {
		t.Fatalf("the other process's tag changed from %s to %s", before, after)
	}
}

// A tag created here and then rejected is removed by its object id, so a tag that replaced it
// in the meantime would stay.
func TestRemoveOwnTag_OnlyRemovesTheExpectedObject(t *testing.T) {
	f := newTagFixture(t)
	f.run(f.work, "tag", "-a", "-m", "someone else's", "v1.0.0", f.tip)
	theirs := f.must(t, f.work, "rev-parse", "refs/tags/v1.0.0")
	stale := strings.Repeat("0", 39) + "1"

	removeOwnTag(context.Background(), f.work, "v1.0.0", stale)
	if got := f.must(t, f.work, "rev-parse", "refs/tags/v1.0.0"); got != theirs {
		t.Fatalf("a tag with another object id was removed or changed: %s", got)
	}
	removeOwnTag(context.Background(), f.work, "v1.0.0", theirs)
	if f.localTagExists(t, "v1.0.0") {
		t.Fatal("the tag with the expected object id was not removed")
	}
}

// `git tag -F -` strips lines starting with '#' by default; the message is kept as given.
func TestCreateReleaseTag_KeepsTheMessageVerbatim(t *testing.T) {
	f := newTagFixture(t)
	req := f.request("v1.0.0")
	req.Message = "Release v1.0.0\n\n# Highlights\n- one"

	if _, err := f.service(t).CreateReleaseTag(context.Background(), req); err != nil {
		t.Fatalf("CreateReleaseTag: %v", err)
	}
	body := f.must(t, f.work, "for-each-ref", "--format=%(contents:body)", "refs/tags/v1.0.0")
	if !strings.Contains(body, "# Highlights") {
		t.Fatalf("the '#' line was stripped from the tag message:\n%s", body)
	}
}
