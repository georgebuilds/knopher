package cli

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/georgebuilds/knopher/internal/frontmatter"
	"github.com/georgebuilds/knopher/internal/okf"
)

// Version is the CLI version string (overrideable via ldflags).
var Version = "0.1.0"

// Exit codes per Knopher CLI contract.
const (
	ExitOK    = 0
	ExitFail  = 1 // Conformance failure in validate, or target/heading/cycle error in show/links/read/neighbors.
	ExitUsage = 2 // Invalid CLI flags, malformed --as-of, unreadable --root, or fatal I/O error.
)

// Env injects process dependencies for hermetic testing.
type Env struct {
	In     io.Reader
	Out    io.Writer
	Err    io.Writer
	Now    func() time.Time
	Getenv func(string) string
	Wd     string
}

type globalConfig struct {
	prog  string
	root  string
	roots []string
	wd    string
	asOf  time.Time
}

type stringListFlag []string

func (s *stringListFlag) String() string { return strings.Join(*s, ",") }
func (s *stringListFlag) Set(v string) error {
	*s = append(*s, v)
	return nil
}

// Run executes the CLI with the given argv and injected environment, returning the exit code.
func Run(args []string, env Env) int {
	if env.Out == nil {
		env.Out = io.Discard
	}
	if env.Err == nil {
		env.Err = io.Discard
	}
	if env.Now == nil {
		env.Now = time.Now
	}
	if env.Getenv == nil {
		env.Getenv = func(string) string { return "" }
	}
	if env.Wd == "" {
		env.Wd, _ = os.Getwd()
	}

	prog := detectProgName(args)
	if len(args) <= 1 {
		printGlobalUsage(env.Err, prog)
		return ExitUsage
	}

	// Parse global flags before the subcommand.
	gfs := flag.NewFlagSet(prog, flag.ContinueOnError)
	gfs.SetOutput(env.Err)
	gfs.Usage = func() { printGlobalUsage(env.Err, prog) }

	var rootFlags stringListFlag
	asOfRaw := ""
	showVersion := false
	gfs.Var(&rootFlags, "root", "Bundle root directory; repeatable for 'search' (default: $KNOPHER_ROOT, $OKF_ROOT, ancestor index.md, or '.')")
	gfs.StringVar(&asOfRaw, "as-of", "", "Reference UTC timestamp (RFC3339 or YYYY-MM-DD)")
	gfs.BoolVar(&showVersion, "version", false, "Print version")

	if err := gfs.Parse(args[1:]); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return ExitOK
		}
		return ExitUsage
	}

	if showVersion {
		fmt.Fprintf(env.Out, "%s %s\n", prog, Version)
		return ExitOK
	}

	rest := gfs.Args()
	if len(rest) == 0 {
		printGlobalUsage(env.Err, prog)
		return ExitUsage
	}

	subcmd := rest[0]
	subArgs := rest[1:]

	switch subcmd {
	case "version":
		fmt.Fprintf(env.Out, "%s %s\n", prog, Version)
		return ExitOK
	case "help":
		return runHelp(env.Out, env.Err, prog, subArgs)
	}

	var nonBlankRoots []string
	for _, r := range rootFlags {
		if t := strings.TrimSpace(r); t != "" {
			nonBlankRoots = append(nonBlankRoots, t)
		}
	}

	// Single-root path (0 or 1 non-blank --root): run resolveBundleRoot unchanged.
	// Resolve --root: --root > $KNOPHER_ROOT > $OKF_ROOT > walk up from Wd stopping at .git > "."
	resolvedRoot := ""
	var multiRoots []string
	if len(nonBlankRoots) <= 1 {
		explicit := ""
		if len(nonBlankRoots) == 1 {
			explicit = nonBlankRoots[0]
		}
		resolvedRoot = resolveBundleRoot(explicit, env.Wd, env.Getenv)
	} else {
		multiRoots = nonBlankRoots
	}

	// Resolve --as-of: CLI flag > KNOPHER_AS_OF > LEAFCUTTER_AS_OF > env.Now().
	if asOfRaw == "" {
		if v := strings.TrimSpace(env.Getenv("KNOPHER_AS_OF")); v != "" {
			asOfRaw = v
		} else if v := strings.TrimSpace(env.Getenv("LEAFCUTTER_AS_OF")); v != "" {
			asOfRaw = v
		}
	}

	asOf := env.Now().UTC()
	if asOfRaw != "" {
		parsed, _, err := okf.ParseTimestamp(asOfRaw)
		if err != nil {
			fmt.Fprintf(env.Err, "%s: invalid --as-of timestamp %q: %v\n", prog, asOfRaw, err)
			return ExitUsage
		}
		asOf = parsed
	}

	cfg := globalConfig{
		prog:  prog,
		root:  resolvedRoot,
		roots: multiRoots,
		wd:    env.Wd,
		asOf:  asOf,
	}

	switch subcmd {
	case "search":
		return runSearch(cfg, subArgs, env)
	case "list":
		return runList(cfg, subArgs, env)
	case "show":
		return runShow(cfg, subArgs, env)
	case "read":
		return runRead(cfg, subArgs, env)
	case "links":
		return runLinks(cfg, subArgs, env)
	case "neighbors", "related":
		return runNeighbors(cfg, subArgs, env)
	case "graph":
		return runGraph(cfg, subArgs, env)
	case "stats":
		return runStats(cfg, subArgs, env)
	case "validate":
		return runValidate(cfg, subArgs, env)
	default:
		fmt.Fprintf(env.Err, "%s: unknown command %q\nRun '%s --help' for usage.\n", prog, subcmd, prog)
		return ExitUsage
	}
}

func detectProgName(args []string) string {
	if len(args) == 0 || strings.TrimSpace(args[0]) == "" {
		return "knopher"
	}
	base := filepath.Base(args[0])
	if base == "" || base == "." || base == "/" {
		return "knopher"
	}
	return base
}

// resolveBundleRoot implements: --root > $KNOPHER_ROOT > $OKF_ROOT > ancestor walk-up
// (stopping at .git) looking for index.md declaring okf_version > fallback to Wd/".".
func resolveBundleRoot(explicit, wd string, getenv func(string) string) string {
	resolveRel := func(p string) string {
		if filepath.IsAbs(p) || wd == "" {
			return p
		}
		return filepath.Join(wd, p)
	}
	if strings.TrimSpace(explicit) != "" {
		return resolveRel(strings.TrimSpace(explicit))
	}
	if v := strings.TrimSpace(getenv("KNOPHER_ROOT")); v != "" {
		return resolveRel(v)
	}
	if v := strings.TrimSpace(getenv("OKF_ROOT")); v != "" {
		return resolveRel(v)
	}

	if wd != "" {
		cur := filepath.Clean(wd)
		for {
			idxPath := filepath.Join(cur, "index.md")
			if hasOKFVersionFrontmatter(idxPath) {
				return cur
			}
			// Stop walking upward at a git repository boundary.
			if _, err := os.Stat(filepath.Join(cur, ".git")); err == nil {
				break
			}
			parent := filepath.Dir(cur)
			if parent == cur {
				break
			}
			cur = parent
		}
		return wd
	}
	return "."
}

func hasOKFVersionFrontmatter(indexPath string) bool {
	raw, err := os.ReadFile(indexPath)
	if err != nil {
		return false
	}
	doc, err := frontmatter.Parse(raw)
	if err != nil || !doc.HasFrontmatter || doc.Root == nil {
		return false
	}
	v := doc.Root.Get("okf_version")
	return v != nil && !v.IsEmpty()
}

func requireSingleRoot(cfg globalConfig, cmd string, env Env) bool {
	if len(cfg.roots) > 1 {
		fmt.Fprintf(env.Err, "%s %s: multiple --root values are only supported by 'search'\n", cfg.prog, cmd)
		return false
	}
	return true
}

func loadBundleWithOpts(cfg globalConfig, opts okf.LoadOptions, env Env) (*okf.Bundle, int) {
	opts.AsOf = cfg.asOf
	b, err := okf.Load(cfg.root, opts)
	if err != nil {
		fmt.Fprintf(env.Err, "%s: %v\n", cfg.prog, err)
		return nil, ExitUsage
	}
	return b, ExitOK
}

func loadBundle(cfg globalConfig, env Env) (*okf.Bundle, int) {
	return loadBundleWithOpts(cfg, okf.LoadOptions{NoPolicy: true}, env)
}

// --- Forgiving reference resolution ---

type refError struct {
	message string
}

func (e *refError) Error() string { return e.message }

// resolveDocRef resolves a user-supplied reference against b deterministically:
// 1. Exact bundle-relative path (or CWD-relative / absolute filesystem path inside b.RootDir)
// 2. ref + ".md"
// 3. ref + "/index.md" (when !conceptsOnly; root index for "" / ".")
// 4. Unique bare filename stem over Concepts only (never matching index.md or log.md).
func resolveDocRef(b *okf.Bundle, cfg globalConfig, rawRef string, conceptsOnly bool) (*okf.Document, error) {
	s := strings.TrimSpace(rawRef)
	if s == "" {
		return nil, &refError{message: "empty target reference"}
	}

	// Build candidate bundle-relative paths.
	var candidates []string
	addCand := func(p string) {
		p = strings.ReplaceAll(p, "\\", "/")
		p = strings.TrimPrefix(p, "/")
		c := path.Clean(p)
		if c == ".." || strings.HasPrefix(c, "../") {
			return
		}
		candidates = append(candidates, c)
	}

	// Check if rawRef is a CWD-relative or absolute path pointing inside b.RootDir
	// (e.g. `knp --root wiki show wiki/cost/budgets.md`).
	if relFromFS, ok := stripBundleRootFromFSPath(b.RootDir, cfg.wd, s); ok {
		addCand(relFromFS)
	}
	addCand(s)

	lookup := func(rel string) (*okf.Document, bool) {
		if canon, isSym := b.SymlinkToCanonical[rel]; isSym {
			rel = canon
		}
		doc, ok := b.DocByPath[rel]
		if !ok {
			return nil, false
		}
		if conceptsOnly && doc.Kind != okf.DocConcept {
			return nil, false
		}
		return doc, true
	}

	// 1. Exact match.
	for _, c := range candidates {
		if c == "." {
			if !conceptsOnly {
				if doc, ok := lookup("index.md"); ok {
					return doc, nil
				}
			}
			continue
		}
		if doc, ok := lookup(c); ok {
			return doc, nil
		}
	}

	// 2. ref + ".md".
	for _, c := range candidates {
		if c == "." || strings.HasSuffix(c, ".md") {
			continue
		}
		if doc, ok := lookup(c + ".md"); ok {
			return doc, nil
		}
	}

	// 3. ref + "/index.md" (for non-concept-only callers such as show/links).
	if !conceptsOnly {
		for _, c := range candidates {
			if c == "." {
				continue
			}
			idxPath := strings.TrimSuffix(c, "/") + "/index.md"
			if doc, ok := lookup(idxPath); ok {
				return doc, nil
			}
		}
	}

	// Check if rawRef names an existing directory that has no index.md -> targeted hint.
	for _, c := range candidates {
		dirPath := strings.TrimSuffix(c, "/")
		if b.Dirs[dirPath] {
			return nil, &refError{
				message: fmt.Sprintf("directory %q has no index.md (try '%s list --prefix %s/')", dirPath, cfg.prog, dirPath),
			}
		}
	}

	// 4. Unique bare filename stem over Concepts ONLY (never colliding on index.md / log.md).
	norm := strings.ReplaceAll(strings.TrimPrefix(s, "/"), "\\", "/")
	if !strings.Contains(norm, "/") {
		stem := strings.TrimSuffix(norm, ".md")
		if stem != "" && stem != "index" && stem != "log" {
			var matches []*okf.Document
			for _, c := range b.Concepts {
				cStem := strings.TrimSuffix(path.Base(c.Path), ".md")
				if cStem == stem {
					if d, ok := b.DocByPath[c.Path]; ok {
						matches = append(matches, d)
					}
				}
			}
			if len(matches) == 1 {
				return matches[0], nil
			}
			if len(matches) > 1 {
				paths := make([]string, len(matches))
				for i, m := range matches {
					paths[i] = m.Path
				}
				sort.Strings(paths)
				return nil, &refError{
					message: fmt.Sprintf("ambiguous reference %q; matching concepts: %s", rawRef, strings.Join(paths, ", ")),
				}
			}
		}
	}

	if conceptsOnly {
		return nil, &refError{message: fmt.Sprintf("concept not found: %s", rawRef)}
	}
	return nil, &refError{message: fmt.Sprintf("document not found: %s", rawRef)}
}

func stripBundleRootFromFSPath(rootDir, wd, rawRef string) (string, bool) {
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return "", false
	}
	if evalRoot, err := filepath.EvalSymlinks(absRoot); err == nil {
		absRoot = evalRoot
	}

	var candidate string
	if filepath.IsAbs(rawRef) {
		candidate = filepath.Clean(rawRef)
	} else if wd != "" {
		candidate = filepath.Clean(filepath.Join(wd, rawRef))
	} else {
		return "", false
	}
	if evalCand, err := filepath.EvalSymlinks(candidate); err == nil {
		candidate = evalCand
	}

	rel, err := filepath.Rel(absRoot, candidate)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

// --- help ---

func printGlobalUsage(w io.Writer, prog string) {
	fmt.Fprintf(w, `Usage: %s [--root DIR ...] [--as-of RFC3339] <command> [flags] [args]

Read, search, traverse, and validate OKF v0.3 Markdown knowledge bundles.

Commands:
  search     Rank concepts with field-weighted BM25F
  list       List concepts from frontmatter (catalog / TOC)
  show       Read a concept, index, heading section, or outline
  read       Build a bounded agent context pack for a concept and its neighbors
  links      List 1-hop inbound and outbound edges with provenance
  neighbors  Walk multi-hop concept neighborhoods (alias: related)
  graph      Export the concept link graph (mermaid, dot, json)
  stats      Summarize bundle size, links, lifecycle, orphans, hubs, and facets
  validate   Check OKF v0.3 conformance and optional editorial policies
  help       Show help for a command
  version    Print version

Global Flags:
  --root DIR        Bundle root directory; repeatable for 'search' (default: $KNOPHER_ROOT, $OKF_ROOT, ancestor index.md, or ".")
  --as-of RFC3339   Reference timestamp for stale_after checks (default $KNOPHER_AS_OF or UTC now)
  --version         Print version
  -h, --help        Show help

Run '%s help <command>' for command-specific flags.
`, prog, prog)
}

func runHelp(out, errW io.Writer, prog string, args []string) int {
	if len(args) == 0 {
		printGlobalUsage(out, prog)
		return ExitOK
	}
	switch args[0] {
	case "search":
		fmt.Fprintf(out, `Usage: %s [--root DIR ...] search [flags] QUERY

Flags:
  --limit N       Maximum results to return (default 8)
  --prefix DIR/   Restrict to paths under a directory prefix
  --type TYPE     Filter by concept type (case-insensitive)
  --tag TAG       Filter by tag (repeatable, case-insensitive)
  --status STATE  Filter by lifecycle status (draft, stable, deprecated)
  --current       Exclude deprecated, unknown-status, and stale concepts
  --paths-only    Print matching paths only (root-joined when multiple --root values are given)
  --json          Emit JSON output to stdout
`, prog)
		return ExitOK
	case "list":
		fmt.Fprintf(out, `Usage: %s [--root DIR] list [flags]

Flags:
  --prefix DIR/          Restrict to paths under a directory prefix
  --type TYPE            Filter by concept type (case-insensitive)
  --tag TAG              Filter by tag (repeatable, case-insensitive)
  --status STATE         Filter by exact status (draft, stable, deprecated)
  --active               Only stable and draft concepts (orthogonal to --stale)
  --deprecated           Only deprecated concepts
  --stale                Only concepts at or past stale_after
  --fresh                Only non-stale concepts
  --unverified           Only concepts with trust tier unverified
  --group-by MODE        Grouping mode: none, dir, or type (default "none")
  --paths-only           Print matching bundle-relative paths only
  --json                 Emit JSON output to stdout
`, prog)
		return ExitOK
	case "show":
		fmt.Fprintf(out, `Usage: %s [--root DIR] show [flags] REF[#HEADING]

Flags:
  --outline            Show metadata summary, link counts, and heading tree
  --follow-superseded  Follow superseded_by chain on deprecated concepts (with cycle detection)
  --json               Emit JSON output to stdout
`, prog)
		return ExitOK
	case "read":
		fmt.Fprintf(out, `Usage: %s [--root DIR] read [flags] REF

Flags:
  --depth N              Outbound link hops to include (default 1)
  --full                 Include full bodies of linked neighbors instead of descriptions
  --max-chars N          Maximum output character budget, 0 for unlimited (default 60000)
  --include-deprecated   Include deprecated neighbors in the pack
  --edge-kind KIND       Restrict traversal to provenance kind(s) (repeatable)
  --json                 Emit JSON output to stdout
`, prog)
		return ExitOK
	case "links":
		fmt.Fprintf(out, `Usage: %s [--root DIR] links [flags] REF

Flags:
  --direction DIR  Edge direction: inbound, outbound, or both (default "both")
  --external       Include external URLs in text output
  --json           Emit JSON output to stdout
`, prog)
		return ExitOK
	case "neighbors", "related":
		fmt.Fprintf(out, `Usage: %s [--root DIR] neighbors [flags] REF

Flags:
  --depth N         Maximum hops from REF (default 1)
  --direction DIR   Traversal direction: inbound, outbound, or both (default "both")
  --edge-kind KIND  Restrict traversal to provenance kind(s) (repeatable)
  --paths-only      Print concept paths only
  --json            Emit JSON output to stdout
`, prog)
		return ExitOK
	case "graph":
		fmt.Fprintf(out, `Usage: %s [--root DIR] graph [flags]

Flags:
  --format FMT      Output format: mermaid, dot, or json (default "mermaid")
  --prefix DIR/     Restrict nodes to a directory prefix
  --current         Exclude deprecated and stale concepts
  --edge-kind KIND  Restrict edges to provenance kind(s) (repeatable)
  --json            Alias for --format json
`, prog)
		return ExitOK
	case "stats":
		fmt.Fprintf(out, `Usage: %s [--root DIR] stats [flags]

Flags:
  --facet NAME  Print frequency table for tags, types, status, or trust
  --json        Emit JSON output to stdout
`, prog)
		return ExitOK
	case "validate":
		fmt.Fprintf(out, `Usage: %s [--root DIR] validate [flags]

Flags:
  --strict                    Exit 1 on warnings in addition to errors
  --no-policy                 Ignore x-knopher policy in bundle-root index.md
  --check-stale               Emit okf/stale-concept warnings for stale concepts
  --fail-on-unresolved        Treat unresolved links, fragments, and paths as errors
  --require-version VER       Require root index.md okf_version to equal VER
  --require-root-field KEY    Require field in root index.md (repeatable)
  --require-field KEY         Require frontmatter field in concepts (repeatable, dot-path)
  --forbid-field KEY          Forbid frontmatter field in concepts (repeatable, dot-path)
  --require-heading HEADING   Require Markdown heading in concepts (repeatable, e.g. "## Related")
  --require-extension-prefix  Warn on unknown frontmatter keys without an x- prefix
  --check-orphans             Warn on concepts with zero inbound bundle links
  --check-index-coverage      Warn when a directory index.md omits a concept in that directory
  --warn-non-concepts         Warn on non-reserved .md files without frontmatter or type
  --check-links-from FILE     Validate relative links and anchors in external Markdown FILE (repeatable)
  --json                      Emit JSON output to stdout
`, prog)
		return ExitOK
	default:
		fmt.Fprintf(errW, "%s: unknown help topic %q\n", prog, args[0])
		return ExitUsage
	}
}

// --- Shared helpers ---

func writeJSON(out, errW io.Writer, prog string, v any) int {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		fmt.Fprintf(errW, "%s: json encode error: %v\n", prog, err)
		return ExitUsage
	}
	return ExitOK
}

// reorderFlags moves flags appearing after positional arguments ahead of them
// so Go's stdlib flag.FlagSet accepts both `cmd --json arg` and `cmd arg --json`.
// Everything after `--` is kept strictly positional.
func reorderFlags(args []string, valueFlags map[string]bool) []string {
	var flagsPart, posPart []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			posPart = append(posPart, args[i:]...)
			break
		}
		if strings.HasPrefix(a, "-") && len(a) > 1 {
			flagsPart = append(flagsPart, a)
			name := strings.TrimLeft(a, "-")
			if !strings.Contains(name, "=") && valueFlags[name] && i+1 < len(args) {
				i++
				flagsPart = append(flagsPart, args[i])
			}
			continue
		}
		posPart = append(posPart, a)
	}
	return append(flagsPart, posPart...)
}

func matchesPrefix(relPath, prefix string) bool {
	if prefix == "" {
		return true
	}
	pfx := strings.ReplaceAll(strings.TrimSpace(prefix), "\\", "/")
	pfx = strings.TrimPrefix(pfx, "/")
	if pfx == "" {
		return true
	}
	pfx = path.Clean(pfx)
	if pfx == "." {
		return true
	}
	if pfx == ".." || strings.HasPrefix(pfx, "../") {
		return false
	}
	if !strings.HasSuffix(pfx, "/") {
		pfx += "/"
	}
	return strings.HasPrefix(relPath, pfx)
}

func makeKindSet(kinds []string) map[string]bool {
	if len(kinds) == 0 {
		return nil
	}
	m := make(map[string]bool, len(kinds))
	for _, k := range kinds {
		if t := strings.TrimSpace(k); t != "" {
			m[t] = true
		}
	}
	return m
}
