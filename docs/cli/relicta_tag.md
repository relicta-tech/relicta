## relicta tag

Sign a tag on a reviewed, merged commit, and nothing else

### Synopsis

Create a signed, annotated tag on a commit that is already merged, without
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
  relicta tag v1.4.0 --commit 3f2a91c0e8b4d7a6f1e2c3b4a5d6e7f8091a2b3c --push

```
relicta tag <tag> --commit <sha> [flags]
```

### Options

```
      --branch string          branch on the remote that must have the commit as its tip (default "main")
      --commit string          full sha of the reviewed, merged commit to tag (required)
      --dry-run[=true|false]   check everything, create and push nothing
  -h, --help[=true|false]      help for tag
      --message string         tag message, kept as given (default: "Release <tag>")
      --push[=true|false]      push the tag (only that ref); the repository's pre-push hook runs
      --remote string          remote whose branch must have the commit as its tip (default: git.default_remote)
```

### Options inherited from parent commands

```
      --allow-untrusted-plugins[=true|false]   load plugins on best-effort sandbox platforms; review 'relicta plugin sandbox-status' first
      --ci[=true|false]                        CI/CD mode: auto-approve, JSON output, non-interactive
  -c, --config string                          config file (default: .relicta.yaml)
      --json[=true|false]                      output results as JSON
      --log string                             alias for --log-level
      --log-level string                       log level (debug, info, warn, error) (default "info")
      --model string                           AI model to use (format: provider/model, e.g., ollama/llama3.2, openai/gpt-4, anthropic/claude-sonnet-4, local/mistral)
      --no-color[=true|false]                  disable colored output
      --redact[=true|false]                    redact secrets and API keys from output (auto-enabled in CI mode)
  -v, --verbose[=true|false]                   enable verbose output
```

### SEE ALSO

* [relicta](relicta.md)	 - The governance layer for software change

