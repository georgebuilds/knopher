package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/georgebuilds/knopher/internal/okf"
)

// rootSpec holds a validated, deduplicated bundle root for multi-root search.
type rootSpec struct {
	path    string      // Cleaned user/CWD-resolved path (used for os.OpenRoot and JSON root output).
	display string      // Injective human label (slash-relative inside wd, else slash-separated path).
	info    os.FileInfo // Directory FileInfo from os.Stat for os.SameFile identity checks.
}

// resolveSearchRoots validates, deduplicates, and checks pairwise disjointness
// for multi-root search invocations (len(raw) >= 2).
// All filesystem I/O and non-directory failures are wrapped in okf.BundleIOError
// so CLI stderr formatting and exit code 2 remain consistent with okf.Load.
func resolveSearchRoots(raw []string, wd string) ([]rootSpec, error) {
	deduped := make([]rootSpec, 0, len(raw))
	for _, r := range raw {
		p := r
		if !filepath.IsAbs(p) && wd != "" {
			p = filepath.Join(wd, p)
		}
		p = filepath.Clean(p)

		info, err := os.Stat(p)
		if err != nil {
			return nil, &okf.BundleIOError{Path: p, Err: err}
		}
		if !info.IsDir() {
			return nil, &okf.BundleIOError{Path: p, Err: errors.New("not a directory")}
		}

		dup := false
		for _, prev := range deduped {
			if os.SameFile(prev.info, info) {
				dup = true
				break
			}
		}
		if dup {
			continue
		}

		deduped = append(deduped, rootSpec{
			path:    p,
			display: displayRoot(p, wd),
			info:    info,
		})
	}

	for i := 0; i < len(deduped); i++ {
		for j := i + 1; j < len(deduped); j++ {
			if nested, err := nestedNonDot(deduped[j], deduped[i]); err != nil {
				return nil, err
			} else if nested {
				return nil, fmt.Errorf("overlapping bundle roots: %q is nested inside %q (pass disjoint bundle roots)", deduped[j].path, deduped[i].path)
			}
			if nested, err := nestedNonDot(deduped[i], deduped[j]); err != nil {
				return nil, err
			} else if nested {
				return nil, fmt.Errorf("overlapping bundle roots: %q is nested inside %q (pass disjoint bundle roots)", deduped[i].path, deduped[j].path)
			}
		}
	}

	return deduped, nil
}

func isDotDirName(name string) bool {
	return strings.HasPrefix(name, ".") && name != "." && name != ".."
}

// nestedNonDot reports whether child's physical directory lies strictly inside
// parent without crossing any dot-prefixed directory segment (which okf.Load skips
// per OKF §3.2). Walking ancestors with os.SameFile handles case-insensitive APFS
// aliases, macOS firmlinks, and multi-drive Windows paths without string comparison.
//
// Known limitation: a bind mount aliasing a subtree of another root cannot be
// detected without walking the directory tree.
func nestedNonDot(child, parent rootSpec) (bool, error) {
	childAbs, err := filepath.Abs(child.path)
	if err != nil {
		return false, &okf.BundleIOError{Path: child.path, Err: err}
	}
	cur, err := filepath.EvalSymlinks(childAbs)
	if err != nil {
		return false, &okf.BundleIOError{Path: child.path, Err: err}
	}

	sawDot := false
	for {
		if isDotDirName(filepath.Base(cur)) {
			sawDot = true
		}
		next := filepath.Dir(cur)
		if next == cur {
			return false, nil
		}
		if info, err := os.Stat(next); err == nil && os.SameFile(info, parent.info) {
			return !sawDot, nil
		}
		cur = next
	}
}

// displayRoot returns an injective human-readable label for a cleaned root path.
// Roots inside wd use a slash-separated path relative to wd (or "." for wd itself);
// roots outside wd use the slash-separated cleaned path without EvalSymlinks rewriting
// so labels match what the user typed (e.g. preserving /tmp vs /private/tmp on macOS).
func displayRoot(specPath, wd string) string {
	cleanSpec := filepath.Clean(specPath)
	if wd != "" {
		cleanWd := filepath.Clean(wd)
		if rel, err := filepath.Rel(cleanWd, cleanSpec); err == nil {
			if rel == "." {
				return "."
			}
			if rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return filepath.ToSlash(rel)
			}
		}
	}
	return filepath.ToSlash(cleanSpec)
}

func joinDisplay(display, relPath string) string {
	if display == "." {
		return "./" + relPath
	}
	if strings.HasSuffix(display, "/") {
		return display + relPath
	}
	return display + "/" + relPath
}
