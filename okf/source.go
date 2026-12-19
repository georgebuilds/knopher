package okf

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

type bundleInventory struct {
	rootDir            string
	regularFiles       []string
	files              map[string]bool
	dirs               map[string]bool
	symlinkToCanonical map[string]string
	walkDiagnostics    []Diagnostic
}

type bundleSource interface {
	enumerate(ctx context.Context, skipPath func(relPath string, isDir bool) bool) (bundleInventory, error)
	readFile(relPath string, maxBytes int64) (raw []byte, tooLarge bool, err error)
}

// rootDiskSource confines all disk reads inside an *os.Root while preserving
// case-sensitive inventory and symlink classification invariants.
type rootDiskSource struct {
	rootDir string
	root    *os.Root
}

func (s *rootDiskSource) enumerate(ctx context.Context, skipPath func(relPath string, isDir bool) bool) (bundleInventory, error) {
	inv := bundleInventory{
		rootDir:            s.rootDir,
		files:              make(map[string]bool),
		dirs:               make(map[string]bool),
		symlinkToCanonical: make(map[string]string),
	}

	var symlinks []string
	walkErr := fs.WalkDir(s.root.FS(), ".", func(relPath string, d fs.DirEntry, err error) error {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if err != nil {
			if relPath == "." {
				return err
			}
			inv.walkDiagnostics = append(inv.walkDiagnostics, Diagnostic{
				Code:     CodeIOError,
				Severity: SeverityError,
				Path:     relPath,
				Message:  fmt.Sprintf("cannot read directory entry: %v", err),
			})
			return nil
		}
		if relPath == "." {
			return nil
		}

		name := d.Name()
		// OKF §3.2 rule 4: Files and directories whose names start with '.' are not part of the bundle.
		if strings.HasPrefix(name, ".") {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}

		if skipPath != nil && skipPath(relPath, d.IsDir()) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}

		typ := d.Type()
		if typ&fs.ModeSymlink != 0 {
			symlinks = append(symlinks, relPath)
			return nil
		}
		if d.IsDir() {
			inv.dirs[relPath] = true
			return nil
		}
		if typ.IsRegular() {
			inv.files[relPath] = true
			inv.regularFiles = append(inv.regularFiles, relPath)
		}
		return nil
	})
	if walkErr != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return bundleInventory{}, ctxErr
		}
		return bundleInventory{}, &BundleIOError{Path: s.rootDir, Err: walkErr}
	}
	if err := ctx.Err(); err != nil {
		return bundleInventory{}, err
	}

	sort.Strings(inv.regularFiles)
	sort.Strings(symlinks)

	// Resolve symlinks safely via os.Root.
	regularInfoCache := make(map[string]os.FileInfo)
	getRegularInfo := func(p string) (os.FileInfo, bool) {
		if fi, ok := regularInfoCache[p]; ok {
			return fi, true
		}
		fi, err := s.root.Lstat(p)
		if err != nil {
			return nil, false
		}
		regularInfoCache[p] = fi
		return fi, true
	}

	for _, symPath := range symlinks {
		info, statErr := s.root.Stat(symPath)
		if statErr != nil {
			res := resolveConfinedSymlink(s.root.Readlink, s.root.Lstat, symPath)
			if res.escaped {
				inv.walkDiagnostics = append(inv.walkDiagnostics, Diagnostic{
					Code:     CodeSymlinkEscaping,
					Severity: SeverityWarning,
					Path:     symPath,
					Message:  fmt.Sprintf("symlink %q escapes bundle root", res.escapeTarget),
				})
			} else {
				inv.walkDiagnostics = append(inv.walkDiagnostics, Diagnostic{
					Code:     CodeSymlinkBroken,
					Severity: SeverityWarning,
					Path:     symPath,
					Message:  fmt.Sprintf("broken symlink: %v", statErr),
				})
			}
			continue
		}

		if info.IsDir() {
			inv.walkDiagnostics = append(inv.walkDiagnostics, Diagnostic{
				Code:     CodeSymlinkDirSkipped,
				Severity: SeverityWarning,
				Path:     symPath,
				Message:  "directory symlink skipped during bundle walk",
			})
			continue
		}

		canonPath, ok := resolveCanonicalSymlink(s.root.Readlink, s.root.Lstat, symPath, inv.files, info, getRegularInfo)
		if ok {
			inv.symlinkToCanonical[symPath] = canonPath
		}
	}

	return inv, nil
}

func (s *rootDiskSource) readFile(relPath string, maxBytes int64) ([]byte, bool, error) {
	f, err := s.root.Open(relPath)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	return readBounded(f, maxBytes)
}

// fsSource adapts any io/fs.FS (embed.FS, os.DirFS, fstest.MapFS, zip.Reader, etc.)
// to the composable bundle loader pipeline.
type fsSource struct {
	fsys fs.FS
}

func (s *fsSource) enumerate(ctx context.Context, skipPath func(relPath string, isDir bool) bool) (bundleInventory, error) {
	if s.fsys == nil {
		return bundleInventory{}, &BundleIOError{Path: ".", Err: fs.ErrInvalid}
	}
	inv := bundleInventory{
		files:              make(map[string]bool),
		dirs:               make(map[string]bool),
		symlinkToCanonical: make(map[string]string),
	}

	var symlinks []string
	walkErr := fs.WalkDir(s.fsys, ".", func(relPath string, d fs.DirEntry, err error) error {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if err != nil {
			if relPath == "." {
				return err
			}
			inv.walkDiagnostics = append(inv.walkDiagnostics, Diagnostic{
				Code:     CodeIOError,
				Severity: SeverityError,
				Path:     relPath,
				Message:  fmt.Sprintf("cannot read directory entry: %v", err),
			})
			return nil
		}
		if relPath == "." {
			return nil
		}

		name := d.Name()
		// OKF §3.2 rule 4: Files and directories whose names start with '.' are not part of the bundle.
		if strings.HasPrefix(name, ".") {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}

		if skipPath != nil && skipPath(relPath, d.IsDir()) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}

		typ := d.Type()
		if typ&fs.ModeSymlink != 0 {
			symlinks = append(symlinks, relPath)
			return nil
		}
		if d.IsDir() {
			inv.dirs[relPath] = true
			return nil
		}
		if typ.IsRegular() {
			inv.files[relPath] = true
			inv.regularFiles = append(inv.regularFiles, relPath)
		}
		return nil
	})
	if walkErr != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return bundleInventory{}, ctxErr
		}
		return bundleInventory{}, &BundleIOError{Path: ".", Err: walkErr}
	}
	if err := ctx.Err(); err != nil {
		return bundleInventory{}, err
	}

	sort.Strings(inv.regularFiles)
	sort.Strings(symlinks)

	rlfs, hasReadLink := s.fsys.(fs.ReadLinkFS)
	regularInfoCache := make(map[string]fs.FileInfo)
	getRegularInfo := func(p string) (fs.FileInfo, bool) {
		if fi, ok := regularInfoCache[p]; ok {
			return fi, true
		}
		var (
			fi  fs.FileInfo
			err error
		)
		if hasReadLink {
			fi, err = rlfs.Lstat(p)
		} else {
			fi, err = fs.Stat(s.fsys, p)
		}
		if err != nil {
			return nil, false
		}
		regularInfoCache[p] = fi
		return fi, true
	}

	for _, symPath := range symlinks {
		if hasReadLink {
			// Resolve component-by-component via Lstat + ReadLink without ever
			// calling fs.Stat outside the bundle root (guards unconfined
			// fs.ReadLinkFS implementations such as os.DirFS against multi-hop
			// escapes and intermediate symlinked directories).
			res := resolveConfinedSymlink(rlfs.ReadLink, rlfs.Lstat, symPath)
			if res.escaped {
				inv.walkDiagnostics = append(inv.walkDiagnostics, Diagnostic{
					Code:     CodeSymlinkEscaping,
					Severity: SeverityWarning,
					Path:     symPath,
					Message:  fmt.Sprintf("symlink %q escapes bundle root", res.escapeTarget),
				})
				continue
			}
			if res.err != nil {
				inv.walkDiagnostics = append(inv.walkDiagnostics, Diagnostic{
					Code:     CodeSymlinkBroken,
					Severity: SeverityWarning,
					Path:     symPath,
					Message:  fmt.Sprintf("broken symlink: %v", res.err),
				})
				continue
			}
			if res.isDir {
				inv.walkDiagnostics = append(inv.walkDiagnostics, Diagnostic{
					Code:     CodeSymlinkDirSkipped,
					Severity: SeverityWarning,
					Path:     symPath,
					Message:  "directory symlink skipped during bundle walk",
				})
				continue
			}
			if inv.files[res.canonPath] {
				inv.symlinkToCanonical[symPath] = res.canonPath
			} else if res.info != nil {
				if canonPath, ok := matchSameFile(inv.files, res.info, getRegularInfo); ok {
					inv.symlinkToCanonical[symPath] = canonPath
				}
			}
			continue
		}

		info, statErr := fs.Stat(s.fsys, symPath)
		if statErr != nil {
			inv.walkDiagnostics = append(inv.walkDiagnostics, Diagnostic{
				Code:     CodeSymlinkBroken,
				Severity: SeverityWarning,
				Path:     symPath,
				Message:  fmt.Sprintf("broken symlink: %v", statErr),
			})
			continue
		}

		if info.IsDir() {
			inv.walkDiagnostics = append(inv.walkDiagnostics, Diagnostic{
				Code:     CodeSymlinkDirSkipped,
				Severity: SeverityWarning,
				Path:     symPath,
				Message:  "directory symlink skipped during bundle walk",
			})
			continue
		}

		if canonPath, ok := matchSameFile(inv.files, info, getRegularInfo); ok {
			inv.symlinkToCanonical[symPath] = canonPath
		}
	}

	return inv, nil
}

func (s *fsSource) readFile(relPath string, maxBytes int64) ([]byte, bool, error) {
	f, err := s.fsys.Open(relPath)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	return readBounded(f, maxBytes)
}

// memorySource serves an in-memory map[string][]byte bundle with deterministic
// directory-tree walking, dot-prefix exclusion, SkipPath, and defensive byte copies.
type memorySource struct {
	rawFiles map[string][]byte
	files    map[string][]byte
}

func (s *memorySource) enumerate(ctx context.Context, skipPath func(relPath string, isDir bool) bool) (bundleInventory, error) {
	if err := ctx.Err(); err != nil {
		return bundleInventory{}, err
	}

	inv := bundleInventory{
		files:              make(map[string]bool),
		dirs:               make(map[string]bool),
		symlinkToCanonical: make(map[string]string),
	}

	normalized := make(map[string][]byte, len(s.rawFiles))
	allDirs := make(map[string]bool)

	// Sort raw keys first so invalid-path errors are deterministic.
	rawKeys := make([]string, 0, len(s.rawFiles))
	for k := range s.rawFiles {
		rawKeys = append(rawKeys, k)
	}
	sort.Strings(rawKeys)

	for _, rawKey := range rawKeys {
		if err := ctx.Err(); err != nil {
			return bundleInventory{}, err
		}
		norm, isDot, err := normalizeMemoryPath(rawKey)
		if err != nil {
			return bundleInventory{}, &BundleIOError{Path: rawKey, Err: err}
		}
		// OKF §3.2 rule 4: dot-prefixed entries are excluded before SkipPath runs.
		if isDot {
			continue
		}
		if _, dup := normalized[norm]; dup {
			return bundleInventory{}, &BundleIOError{Path: rawKey, Err: fmt.Errorf("duplicate normalized path %q: %w", norm, fs.ErrInvalid)}
		}
		normalized[norm] = s.rawFiles[rawKey]
		for dir := path.Dir(norm); dir != "." && dir != ""; dir = path.Dir(dir) {
			allDirs[dir] = true
		}
	}

	// Reject paths that act as both a file and a directory (sorted for deterministic errors).
	normKeys := make([]string, 0, len(normalized))
	for fPath := range normalized {
		normKeys = append(normKeys, fPath)
	}
	sort.Strings(normKeys)
	for _, fPath := range normKeys {
		if allDirs[fPath] {
			return bundleInventory{}, &BundleIOError{Path: fPath, Err: fmt.Errorf("path %q conflicts with directory: %w", fPath, fs.ErrInvalid)}
		}
	}

	// Build a virtual directory tree so SkipPath(dir, true) prunes entire subtrees
	// in deterministic lexicographical order identical to fs.WalkDir.
	type memNode struct {
		dirs  []string
		files []string
	}
	tree := make(map[string]*memNode)
	ensureNode := func(dir string) *memNode {
		n, ok := tree[dir]
		if !ok {
			n = &memNode{}
			tree[dir] = n
		}
		return n
	}

	for d := range allDirs {
		parent := path.Dir(d)
		if parent == "." {
			parent = ""
		}
		ensureNode(parent).dirs = append(ensureNode(parent).dirs, d)
	}
	for f := range normalized {
		parent := path.Dir(f)
		if parent == "." {
			parent = ""
		}
		ensureNode(parent).files = append(ensureNode(parent).files, f)
	}
	for _, n := range tree {
		sort.Strings(n.dirs)
		sort.Strings(n.files)
	}

	accepted := make(map[string][]byte, len(normalized))

	var walk func(dir string) error
	walk = func(dir string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		node := tree[dir]
		if node == nil {
			return nil
		}
		// Visit children in merged lexicographical order (matching fs.WalkDir).
		di, fi := 0, 0
		for di < len(node.dirs) || fi < len(node.files) {
			if err := ctx.Err(); err != nil {
				return err
			}
			visitDir := false
			if di < len(node.dirs) && fi < len(node.files) {
				visitDir = node.dirs[di] < node.files[fi]
			} else if di < len(node.dirs) {
				visitDir = true
			}
			if visitDir {
				childDir := node.dirs[di]
				di++
				if skipPath != nil && skipPath(childDir, true) {
					continue
				}
				inv.dirs[childDir] = true
				if err := walk(childDir); err != nil {
					return err
				}
			} else {
				childFile := node.files[fi]
				fi++
				if skipPath != nil && skipPath(childFile, false) {
					continue
				}
				inv.files[childFile] = true
				inv.regularFiles = append(inv.regularFiles, childFile)
				accepted[childFile] = normalized[childFile]
			}
		}
		return nil
	}

	if err := walk(""); err != nil {
		return bundleInventory{}, err
	}

	sort.Strings(inv.regularFiles)
	s.files = accepted
	return inv, nil
}

func (s *memorySource) readFile(relPath string, maxBytes int64) ([]byte, bool, error) {
	data, ok := s.files[relPath]
	if !ok {
		return nil, false, fs.ErrNotExist
	}
	if maxBytes > 0 && int64(len(data)) > maxBytes {
		return nil, true, nil
	}
	cp := make([]byte, len(data))
	copy(cp, data)
	return cp, false, nil
}

// normalizeMemoryPath validates and cleans a bundle-relative file path for
// LoadMemory and Bundle.WithFile. It returns (cleanPath, hasDotSegment, err).
func normalizeMemoryPath(raw string) (string, bool, error) {
	p := strings.ReplaceAll(strings.TrimSpace(raw), "\\", "/")
	for strings.HasPrefix(p, "/") || strings.HasPrefix(p, "./") {
		p = strings.TrimPrefix(p, "/")
		p = strings.TrimPrefix(p, "./")
	}
	if p == "" || p == "." || strings.HasSuffix(p, "/") {
		return "", false, fmt.Errorf("invalid bundle path %q: %w", raw, fs.ErrInvalid)
	}
	parts := strings.Split(p, "/")
	cleaned := make([]string, 0, len(parts))
	hasDot := false
	for _, seg := range parts {
		switch seg {
		case "", ".":
			continue
		case "..":
			return "", false, fmt.Errorf("path %q escapes bundle root: %w", raw, fs.ErrInvalid)
		default:
			if strings.HasPrefix(seg, ".") {
				hasDot = true
			}
			cleaned = append(cleaned, seg)
		}
	}
	if len(cleaned) == 0 {
		return "", false, fmt.Errorf("invalid bundle path %q: %w", raw, fs.ErrInvalid)
	}
	return strings.Join(cleaned, "/"), hasDot, nil
}

// detectCaseCollisions emits okf/case-collision warnings for sorted file paths
// that differ only by ASCII/Unicode case (per OKF §6).
func detectCaseCollisions(sortedFiles []string) []Diagnostic {
	var diags []Diagnostic
	lowerSeen := make(map[string]string, len(sortedFiles))
	for _, p := range sortedFiles {
		lp := strings.ToLower(p)
		if first, dup := lowerSeen[lp]; dup {
			diags = append(diags, Diagnostic{
				Code:     CodeCaseCollision,
				Severity: SeverityWarning,
				Path:     p,
				Message:  fmt.Sprintf("path differs from %q only by case", first),
			})
		} else {
			lowerSeen[lp] = p
		}
	}
	return diags
}

const maxSymlinkHops = 40

type confinedSymlinkResult struct {
	canonPath    string
	info         fs.FileInfo
	isDir        bool
	escaped      bool
	escapeTarget string
	err          error
}

// resolveConfinedSymlink resolves symPath component-by-component using only
// lstat and readLink inside the bundle root, catching multi-hop escapes,
// intermediate symlinked directory escapes, and symlink loops without ever
// calling fs.Stat outside the root.
func resolveConfinedSymlink(
	readLink func(string) (string, error),
	lstat func(string) (fs.FileInfo, error),
	symPath string,
) confinedSymlinkResult {
	var resolved []string
	remaining := strings.Split(symPath, "/")
	mustBeDir := false
	hops := 0
	lastTarget := symPath

	for len(remaining) > 0 {
		seg := remaining[0]
		remaining = remaining[1:]

		switch seg {
		case "", ".":
			continue
		case "..":
			if len(resolved) == 0 {
				return confinedSymlinkResult{escaped: true, escapeTarget: lastTarget}
			}
			resolved = resolved[:len(resolved)-1]
			continue
		}

		cand := seg
		if len(resolved) > 0 {
			cand = strings.Join(resolved, "/") + "/" + seg
		}

		fi, err := lstat(cand)
		if err != nil {
			return confinedSymlinkResult{err: err}
		}

		if fi.Mode()&fs.ModeSymlink != 0 {
			hops++
			if hops > maxSymlinkHops {
				return confinedSymlinkResult{err: errors.New("too many levels of symbolic links")}
			}
			target, err := readLink(cand)
			if err != nil {
				return confinedSymlinkResult{err: err}
			}
			if target == "" {
				return confinedSymlinkResult{err: fs.ErrInvalid}
			}
			lastTarget = target
			slashTarget := filepath.ToSlash(target)
			if filepath.IsAbs(target) || strings.HasPrefix(slashTarget, "/") {
				return confinedSymlinkResult{escaped: true, escapeTarget: target}
			}
			if len(remaining) == 0 && strings.HasSuffix(slashTarget, "/") {
				mustBeDir = true
			}
			targetParts := strings.Split(slashTarget, "/")
			next := make([]string, 0, len(targetParts)+len(remaining))
			next = append(next, targetParts...)
			next = append(next, remaining...)
			remaining = next
			continue
		}

		if len(remaining) > 0 && !fi.IsDir() {
			return confinedSymlinkResult{err: fmt.Errorf("%q is not a directory: %w", cand, fs.ErrInvalid)}
		}
		resolved = append(resolved, seg)
		if len(remaining) == 0 {
			if mustBeDir && !fi.IsDir() {
				return confinedSymlinkResult{err: fmt.Errorf("%q is not a directory: %w", cand, fs.ErrInvalid)}
			}
			return confinedSymlinkResult{
				canonPath: cand,
				info:      fi,
				isDir:     fi.IsDir(),
			}
		}
	}

	// Resolved to a directory (for example "." or bundle root via "..").
	return confinedSymlinkResult{isDir: true}
}

func resolveCanonicalSymlink(
	readLink func(string) (string, error),
	lstat func(string) (fs.FileInfo, error),
	symPath string,
	regularFiles map[string]bool,
	symInfo fs.FileInfo,
	getRegularInfo func(string) (fs.FileInfo, bool),
) (string, bool) {
	if readLink != nil && lstat != nil {
		res := resolveConfinedSymlink(readLink, lstat, symPath)
		if res.escaped || res.err != nil || res.isDir {
			return "", false
		}
		if regularFiles[res.canonPath] {
			return res.canonPath, true
		}
	}
	return matchSameFile(regularFiles, symInfo, getRegularInfo)
}

func matchSameFile(
	regularFiles map[string]bool,
	symInfo fs.FileInfo,
	getRegularInfo func(string) (fs.FileInfo, bool),
) (string, bool) {
	// Deterministic fallback by sorted regular file paths when SameFile matches.
	sorted := make([]string, 0, len(regularFiles))
	for p := range regularFiles {
		sorted = append(sorted, p)
	}
	sort.Strings(sorted)
	for _, p := range sorted {
		if fi, ok := getRegularInfo(p); ok && os.SameFile(symInfo, fi) {
			return p, true
		}
	}
	return "", false
}

func readBounded(f fs.File, maxBytes int64) ([]byte, bool, error) {
	fi, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	if maxBytes > 0 && fi.Size() > maxBytes {
		return nil, true, nil
	}

	if maxBytes <= 0 {
		raw, err := io.ReadAll(f)
		return raw, false, err
	}

	// Compute an overflow-safe upper cap in int (at most maxBytes+1 so we can
	// detect a file growing past maxBytes without unbounded allocation, clamped
	// to math.MaxInt for 32-bit platforms and maxBytes == math.MaxInt64).
	var maxCap int
	if maxBytes >= int64(math.MaxInt) {
		maxCap = math.MaxInt
	} else {
		maxCap = int(maxBytes) + 1
	}

	// Read directly into a single preallocated buffer (matching os.ReadFile),
	// capping growth at maxCap so files that grow concurrently cannot trigger
	// unbounded allocations.
	size := fi.Size()
	var initCap int
	switch {
	case size <= 0:
		initCap = 512
	case size >= int64(maxCap):
		initCap = maxCap
	default:
		initCap = int(size) + 1
	}
	if initCap < 512 {
		initCap = 512
	}
	if initCap > maxCap {
		initCap = maxCap
	}

	buf := make([]byte, 0, initCap)
	for {
		if len(buf) == cap(buf) {
			if int64(len(buf)) > maxBytes {
				return nil, true, nil
			}
			if cap(buf) >= maxCap {
				var probe [1]byte
				n, rerr := f.Read(probe[:])
				if n > 0 {
					return nil, true, nil
				}
				if rerr == io.EOF {
					return buf, false, nil
				}
				if rerr != nil {
					return nil, false, rerr
				}
				continue
			}
			var nextCap int
			if cap(buf) > maxCap/2 {
				nextCap = maxCap
			} else {
				nextCap = cap(buf) * 2
			}
			grown := make([]byte, len(buf), nextCap)
			copy(grown, buf)
			buf = grown
		}
		n, rerr := f.Read(buf[len(buf):cap(buf)])
		buf = buf[:len(buf)+n]
		if int64(len(buf)) > maxBytes {
			return nil, true, nil
		}
		if rerr == io.EOF {
			return buf, false, nil
		}
		if rerr != nil {
			return nil, false, rerr
		}
	}
}
