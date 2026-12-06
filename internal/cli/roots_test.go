package cli

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/georgebuilds/knopher/internal/okf"
)

func makeRootSpec(t *testing.T, p, wd string) rootSpec {
	t.Helper()
	info, err := os.Stat(p)
	if err != nil {
		t.Fatalf("stat %s: %v", p, err)
	}
	return rootSpec{
		path:    filepath.Clean(p),
		display: displayRoot(p, wd),
		info:    info,
	}
}

func TestNestedNonDot(t *testing.T) {
	base := t.TempDir()
	repo := filepath.Join(base, "repo")
	docsWiki := filepath.Join(repo, "docs", "wiki")
	dotNotes := filepath.Join(repo, ".notes")
	dotNotesWiki := filepath.Join(dotNotes, "wiki")
	dotNotesHiddenWiki := filepath.Join(dotNotes, ".hidden", "wiki")
	sibling := filepath.Join(base, "other-wiki")

	for _, d := range []string{docsWiki, dotNotesWiki, dotNotesHiddenWiki, sibling} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}

	rRepo := makeRootSpec(t, repo, base)
	rDocsWiki := makeRootSpec(t, docsWiki, base)
	rDotNotes := makeRootSpec(t, dotNotes, base)
	rDotNotesWiki := makeRootSpec(t, dotNotesWiki, base)
	rDotNotesHiddenWiki := makeRootSpec(t, dotNotesHiddenWiki, base)
	rSibling := makeRootSpec(t, sibling, base)

	cases := []struct {
		name   string
		child  rootSpec
		parent rootSpec
		want   bool
	}{
		{"nested non-dot child", rDocsWiki, rRepo, true},
		{"parent is not nested in child", rRepo, rDocsWiki, false},
		{"dot-dir descendant allowed", rDotNotesWiki, rRepo, false},
		{"direct dot-dir child allowed", rDotNotes, rRepo, false},
		{"nested non-dot inside dot root rejected", rDotNotesWiki, rDotNotes, true},
		{"dot-dir inside dot root allowed", rDotNotesHiddenWiki, rDotNotes, false},
		{"disjoint siblings allowed", rSibling, rRepo, false},
		{"disjoint siblings reversed allowed", rRepo, rSibling, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := nestedNonDot(tc.child, tc.parent)
			if err != nil {
				t.Fatalf("nestedNonDot error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("nestedNonDot(%q, %q) = %v, want %v", tc.child.path, tc.parent.path, got, tc.want)
			}
		})
	}

	// Verify resolveSearchRoots rejects nested non-dot roots in both orders.
	for _, pair := range [][]string{
		{repo, docsWiki},
		{docsWiki, repo},
		{dotNotes, dotNotesWiki},
		{dotNotesWiki, dotNotes},
	} {
		_, err := resolveSearchRoots(pair, base)
		if err == nil || !strings.Contains(err.Error(), "overlapping bundle roots") {
			t.Fatalf("resolveSearchRoots(%v) expected overlapping error, got %v", pair, err)
		}
	}

	// Verify resolveSearchRoots allows dot-dir separated roots in both orders.
	for _, pair := range [][]string{
		{repo, dotNotesWiki},
		{dotNotesWiki, repo},
		{repo, dotNotes},
		{dotNotes, repo},
	} {
		specs, err := resolveSearchRoots(pair, base)
		if err != nil || len(specs) != 2 {
			t.Fatalf("resolveSearchRoots(%v) expected 2 disjoint roots, got specs=%v err=%v", pair, specs, err)
		}
	}
}

func TestNestedNonDotSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink tests skipped on windows")
	}

	base := t.TempDir()
	repo := filepath.Join(base, "repo")
	realSub := filepath.Join(repo, "real-sub")
	external := filepath.Join(base, "external-wiki")
	for _, d := range []string{realSub, external} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}

	extLink := filepath.Join(repo, "ext-link")
	if err := os.Symlink(external, extLink); err != nil {
		t.Fatalf("symlink ext-link: %v", err)
	}
	intLink := filepath.Join(repo, "int-link")
	if err := os.Symlink(realSub, intLink); err != nil {
		t.Fatalf("symlink int-link: %v", err)
	}
	symRepo := filepath.Join(base, "sym-repo")
	if err := os.Symlink(repo, symRepo); err != nil {
		t.Fatalf("symlink sym-repo: %v", err)
	}

	// External dir symlink inside repo is disjoint (okf.Load skips dir symlinks).
	specs, err := resolveSearchRoots([]string{repo, extLink}, base)
	if err != nil || len(specs) != 2 {
		t.Fatalf("external dir symlink should be allowed: specs=%v err=%v", specs, err)
	}
	// Display and path preserve the typed symlink path rather than rewriting via EvalSymlinks.
	if specs[1].display != "repo/ext-link" {
		t.Fatalf("expected typed display 'repo/ext-link', got %q", specs[1].display)
	}

	// Internal dir symlink pointing to repo/real-sub overlaps with repo (in both orders).
	for _, pair := range [][]string{{repo, intLink}, {intLink, repo}} {
		if _, err := resolveSearchRoots(pair, base); err == nil || !strings.Contains(err.Error(), "overlapping bundle roots") {
			t.Fatalf("internal dir symlink %v should be rejected as overlapping, got %v", pair, err)
		}
	}

	// Symlinked parent + child inside physical parent overlaps (in both orders).
	for _, pair := range [][]string{{symRepo, realSub}, {realSub, symRepo}} {
		if _, err := resolveSearchRoots(pair, base); err == nil || !strings.Contains(err.Error(), "overlapping bundle roots") {
			t.Fatalf("symlinked parent %v should be rejected as overlapping, got %v", pair, err)
		}
	}

	// Duplicate via symlink deduplicates via os.SameFile, keeping first-seen path and display.
	specs, err = resolveSearchRoots([]string{symRepo, repo}, base)
	if err != nil || len(specs) != 1 {
		t.Fatalf("expected symlink alias deduplicated to 1 root, got specs=%v err=%v", specs, err)
	}
	if specs[0].path != symRepo || specs[0].display != "sym-repo" {
		t.Fatalf("expected first-seen symlink path preserved, got path=%q display=%q", specs[0].path, specs[0].display)
	}
}

func TestResolveSearchRootsErrorsWrappedAsBundleIOError(t *testing.T) {
	base := t.TempDir()
	valid := filepath.Join(base, "valid")
	if err := os.MkdirAll(valid, 0o755); err != nil {
		t.Fatal(err)
	}
	regFile := filepath.Join(base, "README.md")
	if err := os.WriteFile(regFile, []byte("# hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Missing directory -> okf.BundleIOError.
	_, err := resolveSearchRoots([]string{valid, filepath.Join(base, "no-such-dir")}, base)
	var ioErr *okf.BundleIOError
	if !errors.As(err, &ioErr) {
		t.Fatalf("expected *okf.BundleIOError for missing root, got %T: %v", err, err)
	}

	// Regular file -> okf.BundleIOError ("not a directory").
	_, err = resolveSearchRoots([]string{valid, regFile}, base)
	ioErr = nil
	if !errors.As(err, &ioErr) || !strings.Contains(err.Error(), "not a directory") {
		t.Fatalf("expected *okf.BundleIOError with not a directory, got %T: %v", err, err)
	}
}

func TestDisplayRootAndJoinDisplay(t *testing.T) {
	base := t.TempDir()
	wd := filepath.Join(base, "workspace")

	if got := displayRoot(wd, wd); got != "." {
		t.Fatalf("displayRoot(wd, wd) = %q, want '.'", got)
	}
	if got := displayRoot(filepath.Join(wd, "commerce-wiki"), wd); got != "commerce-wiki" {
		t.Fatalf("displayRoot inside wd = %q, want 'commerce-wiki'", got)
	}
	if got := displayRoot(filepath.Join(wd, ".notes", "wiki"), wd); got != ".notes/wiki" {
		t.Fatalf("displayRoot dot dir = %q, want '.notes/wiki'", got)
	}
	if got := displayRoot(filepath.Join(wd, "..other"), wd); got != "..other" {
		t.Fatalf("displayRoot '..other' = %q, want '..other'", got)
	}
	ext := filepath.Join(base, "external", "wiki")
	if got := displayRoot(ext, wd); got != filepath.ToSlash(ext) {
		t.Fatalf("displayRoot outside wd = %q, want %q", got, filepath.ToSlash(ext))
	}

	if got := joinDisplay(".", "tables/orders.md"); got != "./tables/orders.md" {
		t.Fatalf("joinDisplay('.') = %q", got)
	}
	if got := joinDisplay("commerce-wiki", "tables/orders.md"); got != "commerce-wiki/tables/orders.md" {
		t.Fatalf("joinDisplay('commerce-wiki') = %q", got)
	}
	if got := joinDisplay("/mnt/wiki", "tables/orders.md"); got != "/mnt/wiki/tables/orders.md" {
		t.Fatalf("joinDisplay('/mnt/wiki') = %q", got)
	}
	if got := joinDisplay("/", "tables/orders.md"); got != "/tables/orders.md" {
		t.Fatalf("joinDisplay('/') = %q", got)
	}
}
