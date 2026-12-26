package cli

import (
	"strings"
	"testing"
)

func TestReleaseTagVersion(t *testing.T) {
	tests := []struct {
		prefix, tag string
		want        string
		wantErr     string
	}{
		{"v", "v1.2.3", "1.2.3", ""},
		{"v", "v2.0.0-rc.1", "2.0.0-rc.1", ""},
		{"", "1.2.3", "1.2.3", ""},
		{"release-", "release-0.4.0", "0.4.0", ""},
		{"v", "1.2.3", "", "prefix"},
		{"v", "v1.2", "", "semantic version"},
		{"v", "vfoo", "", "semantic version"},
		{"v", "v1.2.3+build.5", "", "build metadata"},
	}
	for _, tt := range tests {
		t.Run(tt.prefix+"|"+tt.tag, func(t *testing.T) {
			got, err := releaseTagVersion(tt.prefix, tt.tag)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err = %v, want it to mention %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got.String() != tt.want {
				t.Fatalf("got %s, want %s", got, tt.want)
			}
		})
	}
}

func TestRequireNewerThanExistingTags(t *testing.T) {
	existing := []string{"v1.0.0", "v1.1.0", "v1.1.1", "v2.0.0-rc.1", "not-a-version", "x1.9.9", "release-9.0.0"}
	tests := []struct {
		tag     string
		wantErr string
	}{
		{"v2.0.0", ""}, // the release after its own rc
		{"v2.1.0", ""},
		{"v2.0.0-rc.2", ""},
		{"v2.0.0-rc.1", "already exists"}, // the tag itself exists
		{"v1.1.2", "not newer"},           // a patch on an older line: the documented limit
		{"v0.9.0", "not newer"},
	}
	for _, tt := range tests {
		t.Run(tt.tag, func(t *testing.T) {
			v, err := releaseTagVersion("v", tt.tag)
			if err != nil {
				t.Fatal(err)
			}
			err = requireNewerThanExistingTags("v", v, existing)
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err = %v, want it to mention %q", err, tt.wantErr)
			}
			if !strings.Contains(err.Error(), "v2.0.0-rc.1") {
				t.Fatalf("the refusal should name the highest tag, got %v", err)
			}
		})
	}
}

func TestChangelogHasEntry(t *testing.T) {
	changelog := `# Changelog

## [Unreleased]

## [1.2.0] - 2026-12-25

### Added
- something

## v1.1.0 (2026-11-01)

## 1.0.0
`
	tests := []struct {
		version string
		want    bool
	}{
		{"1.2.0", true},
		{"1.1.0", true},
		{"1.0.0", true},
		{"1.2.1", false},
		{"1.2", false},
		{"2.0.0", false},
	}
	for _, tt := range tests {
		if got := changelogHasEntry(changelog, tt.version); got != tt.want {
			t.Errorf("changelogHasEntry(%q) = %v, want %v", tt.version, got, tt.want)
		}
	}
	if changelogHasEntry("", "1.0.0") {
		t.Error("an empty changelog has no entry")
	}
	if changelogHasEntry("- bumped to 1.2.0 in a bullet\n", "1.2.0") {
		t.Error("only headings count as entries")
	}
}

func TestRequireNewerThanExistingTags_NamesAnExistingTagAsSuch(t *testing.T) {
	v, err := releaseTagVersion("v", "v1.1.0")
	if err != nil {
		t.Fatal(err)
	}
	err = requireNewerThanExistingTags("v", v, []string{"v1.0.0", "v1.1.0", "v1.2.0"})
	if err == nil || !strings.Contains(err.Error(), "v1.1.0 already exists") {
		t.Fatalf("an existing tag should be reported as existing, got %v", err)
	}
}

func TestValidateTagCommitArgument(t *testing.T) {
	if err := validateTagCommitArgument("3f2a91c0e8b4d7a6f1e2c3b4a5d6e7f8091a2b3c"); err != nil {
		t.Fatalf("a full sha-1 is valid: %v", err)
	}
	for _, bad := range []string{"", "3f2a91c", "main", "HEAD", "3F2A91C0E8B4D7A6F1E2C3B4A5D6E7F8091A2B3C"} {
		if err := validateTagCommitArgument(bad); err == nil || !strings.Contains(err.Error(), "full commit") {
			t.Errorf("%q: want a refusal naming the full commit id, got %v", bad, err)
		}
	}
}
