package okf

import (
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/georgebuilds/knopher/frontmatter"
	"github.com/georgebuilds/knopher/mdscan"
	"github.com/georgebuilds/knopher/search"
)

// DefaultMaxFileBytes is the default per-file size cap (16 MiB) enforced by
// LoadContext when LoadOptions.MaxFileBytes is zero.
const DefaultMaxFileBytes int64 = 16 << 20

// Severity represents a validation diagnostic severity level.
type Severity string

const (
	SeverityError   Severity = "error"
	SeverityWarning Severity = "warning"
)

// DocKind classifies every Markdown file inside a bundle per OKF §3.1–§3.2.
type DocKind string

const (
	DocConcept DocKind = "concept"
	DocIndex   DocKind = "index"
	DocLog     DocKind = "log"
	DocOther   DocKind = "other"
)

// Rule codes for OKF conformance diagnostics (okf/*) and opt-in editorial policies (policy/*).
const (
	CodeLogFrontmatter          = "okf/log-frontmatter"
	CodeLogDateHeading          = "okf/log-date-heading"
	CodeLogDateOrder            = "okf/log-date-order"
	CodeSubdirIndexFrontmatter  = "okf/subdir-index-frontmatter"
	CodeMissingType             = "okf/missing-type"
	CodeMissingRequiredField    = "okf/missing-required-field"
	CodeMissingRuntime          = "okf/missing-runtime"
	CodeNonStringField          = "okf/non-string-field"
	CodeScalarTags              = "okf/scalar-tags"
	CodeInvalidActor            = "okf/invalid-actor"
	CodeInvalidTimestamp        = "okf/invalid-timestamp"
	CodeGeneratedDateOnly       = "okf/generated-date-only"
	CodeUnknownStatus           = "okf/unknown-status"
	CodeStaleConcept            = "okf/stale-concept"
	CodeSupersededNotDeprecated = "okf/superseded-by-not-deprecated"
	CodeDanglingSupersededBy    = "okf/dangling-superseded-by"
	CodeSupersededCycle         = "okf/superseded-by-cycle"
	CodeUnresolvedLink          = "okf/unresolved-link"
	CodeUnresolvedFragment      = "okf/unresolved-fragment"
	CodeUnresolvedPath          = "okf/unresolved-path"
	CodeInvalidURI              = "okf/invalid-uri"
	CodeSymlinkDirSkipped       = "okf/symlink-dir-skipped"
	CodeSymlinkEscaping         = "okf/symlink-escaping"
	CodeSymlinkBroken           = "okf/symlink-broken"
	CodeCaseCollision           = "okf/case-collision"
	CodeAttestationIncomplete   = "okf/attestation-incomplete"
	CodeFileTooLarge            = "okf/file-too-large"
	CodeUnsupportedVersion      = "okf/unsupported-version"
	CodeInvalidPolicy           = "okf/invalid-policy"
	CodeUnknownPolicyKey        = "okf/unknown-policy-key"
	CodeIOError                 = "okf/io-error"

	CodePolicyVersionMismatch        = "policy/version-mismatch"
	CodePolicyMissingRootField       = "policy/missing-root-field"
	CodePolicyMissingField           = "policy/missing-field"
	CodePolicyForbiddenField         = "policy/forbidden-field"
	CodePolicyMissingHeading         = "policy/missing-heading"
	CodePolicyUnprefixedExtensionKey = "policy/unprefixed-extension-key"
	CodePolicyOrphan                 = "policy/orphan"
	CodePolicyUnindexedConcept       = "policy/unindexed-concept"
	CodePolicyNonConcept             = "policy/non-concept"
	CodePolicyExternalBrokenLink     = "policy/external-broken-link"
	CodePolicyExternalBrokenFragment = "policy/external-broken-fragment"
)

// Edge provenance kinds.
const (
	EdgeMarkdownLink     = "markdown_link"
	EdgeFootnoteRef      = "footnote_ref"
	EdgeSupersededBy     = "superseded_by"
	EdgeExecutorResource = "executor.resource"
	EdgeAttesterResource = "attester.resource"
	EdgeComputation      = "computation"
	EdgeSourcesResource  = "sources.resource"
	EdgeResource         = "resource"
)

// Trust tier values calculated per OKF §5.3.
const (
	TrustUnverified       = "unverified"
	TrustMachineConfirmed = "machine-confirmed"
	TrustHumanReviewed    = "human-reviewed"
)

// VersionMode controls version-gated OKF conformance and resolution rules.
type VersionMode int

const (
	VersionUnversioned VersionMode = iota
	VersionLegacy                  // declared 0.1 or 0.2
	Version03                      // declared 0.3 (or newer)
)

// BundleIOError wraps fatal bundle-root I/O errors (mapped to CLI exit code 2).
type BundleIOError struct {
	Path string
	Err  error
}

func (e *BundleIOError) Error() string {
	return fmt.Sprintf("cannot open bundle root %q: %v", e.Path, e.Err)
}

func (e *BundleIOError) Unwrap() error { return e.Err }

// ErrSupersededCycle is returned when following superseded_by encounters a loop.
var ErrSupersededCycle = errors.New("superseded_by cycle detected")

// Diagnostic is a stable, sorted validation finding.
type Diagnostic struct {
	Code     string   `json:"code"`
	Severity Severity `json:"severity"`
	Path     string   `json:"path"`
	Line     int      `json:"line,omitempty"`
	Message  string   `json:"message"`
}

// Edge is a directed relationship with explicit provenance.
type Edge struct {
	From string `json:"from"`
	To   string `json:"to"`
	Kind string `json:"kind"`
	Line int    `json:"line,omitempty"`
}

// BundleMeta holds optional metadata from bundle-root index.md frontmatter.
type BundleMeta struct {
	OKFVersion  string `json:"okf_version,omitempty"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	License     string `json:"license,omitempty"`
}

// Source represents one entry in a concept's `sources` frontmatter list.
type Source struct {
	ID            string
	Resource      string
	Title         string
	Author        string
	UsageCount    int64
	HasUsageCount bool
	LastModified  *time.Time
	Line          int
}

// ActorEvent represents a `generated` or `verified` actor+timestamp record.
type ActorEvent struct {
	By    string
	At    time.Time
	HasAt bool
	Line  int
}

// Parameter represents an Attested Computation parameter entry.
type Parameter struct {
	Name     string
	Type     string
	Required bool
	Line     int
}

type pathFieldRef struct {
	kind  string
	raw   string
	line  int
	scope bool // true for sources[].resource which may be a scope descriptor
}

// Document represents any Markdown file in the bundle (concept, index, log, or other).
type Document struct {
	Path           string
	Kind           DocKind
	HasFrontmatter bool
	Frontmatter    *frontmatter.Node
	RawBytes       []byte
	BodyStart      int
	BodyStartLine  int
	Scan           mdscan.Result
	Concept        *Concept // non-nil only when Kind == DocConcept
	ExternalLinks  []string
	ParseErr       bool
}

// DisplayTitle returns the concept title, or first Markdown heading, or path fallback.
func (d *Document) DisplayTitle() string {
	if d.Concept != nil {
		return d.Concept.DisplayTitle()
	}
	if d.Frontmatter != nil {
		if t, ok := d.Frontmatter.Get("title").AsString(); ok && strings.TrimSpace(t) != "" {
			return strings.TrimSpace(t)
		}
	}
	if len(d.Scan.Headings) > 0 && strings.TrimSpace(d.Scan.Headings[0].Text) != "" {
		return strings.TrimSpace(d.Scan.Headings[0].Text)
	}
	return d.Path
}

// Concept is a parsed OKF concept document.
type Concept struct {
	Path                 string
	ID                   string
	Type                 string
	Title                string
	Description          string
	Resource             string
	Tags                 []string
	Status               string
	StatusKnown          bool
	SupersededByRaw      string
	SupersededBy         string
	SupersededByLine     int
	StaleAfterRaw        string
	StaleAfter           *time.Time
	Stale                bool
	StaleMalformed       bool
	Generated            *ActorEvent
	Verified             []ActorEvent
	TrustTier            string
	VerifiedBeforeChange bool
	Sources              []Source
	Runtime              string
	Parameters           []Parameter
	ComputationRaw       string
	ComputationPath      string
	ExecutorResource     string
	ExecutorReceipt      []string
	AttesterResource     string
	Attestable           bool
	RawBytes             []byte
	BodyStart            int
	BodyStartLine        int
	Frontmatter          *frontmatter.Node
	Scan                 mdscan.Result

	pathRefs []pathFieldRef
}

// DisplayTitle returns the concept's explicit title, or a readable fallback from its filename.
func (c *Concept) DisplayTitle() string {
	if c.Title != "" {
		return c.Title
	}
	return strings.TrimSuffix(path.Base(c.Path), ".md")
}

// IsActive reports whether status is stable or draft (regardless of staleness).
func (c *Concept) IsActive() bool {
	return c.StatusKnown && c.Status != "deprecated"
}

// IsCurrent reports whether the concept passes OKF current-knowledge filtering
// (active status and not stale).
func (c *Concept) IsCurrent() bool {
	return c.IsActive() && !c.Stale
}

// Bundle holds the complete loaded state of an OKF bundle.
type Bundle struct {
	RootDir            string
	AsOf               time.Time
	Meta               BundleMeta
	VersionMode        VersionMode
	SpecVersion        SpecVersion
	EffectivePolicy    Policy
	Docs               []*Document
	DocByPath          map[string]*Document
	Concepts           []*Concept
	ConceptByPath      map[string]*Concept
	Files              map[string]bool
	Dirs               map[string]bool
	SymlinkToCanonical map[string]string

	// Concept-to-concept edges (deduplicated by From, To, Kind).
	Edges    []Edge
	Outbound map[string][]Edge
	Inbound  map[string][]Edge

	// Document-level edges across all bundle Markdown files (including index.md and log.md).
	DocEdges    []Edge
	DocOutbound map[string][]Edge
	DocInbound  map[string][]Edge

	Diagnostics []Diagnostic
}

// HasErrors reports whether any diagnostic has SeverityError.
func (b *Bundle) HasErrors() bool {
	for _, d := range b.Diagnostics {
		if d.Severity == SeverityError {
			return true
		}
	}
	return false
}

// DiagnosticCounts returns counts of error and warning diagnostics.
func (b *Bundle) DiagnosticCounts() (errs, warns int) {
	for _, d := range b.Diagnostics {
		if d.Severity == SeverityError {
			errs++
		} else {
			warns++
		}
	}
	return errs, warns
}

// SearchDocuments projects all concepts in b into search.Document values ready
// for search.Search. The opaque source identifier is echoed onto every returned
// document and resulting search.Hit.Source (useful when searching multiple
// bundles in one unified corpus).
func (b *Bundle) SearchDocuments(source int) []search.Document {
	if b == nil || len(b.Concepts) == 0 {
		return nil
	}
	docs := make([]search.Document, 0, len(b.Concepts))
	for _, c := range b.Concepts {
		body := ""
		if c.BodyStart < len(c.RawBytes) {
			body = string(c.RawBytes[c.BodyStart:])
		}
		docs = append(docs, search.Document{
			Source:        source,
			Path:          c.Path,
			Title:         c.DisplayTitle(),
			Type:          c.Type,
			Description:   c.Description,
			Tags:          c.Tags,
			Body:          body,
			BodyStartLine: c.BodyStartLine,
			Status:        c.Status,
			StatusKnown:   c.StatusKnown,
			Stale:         c.Stale,
			TrustTier:     c.TrustTier,
			SupersededBy:  c.SupersededBy,
		})
	}
	return docs
}

// SortDiagnostics sorts diagnostics deterministically by path, line, severity
// (errors before warnings), code, and message.
func SortDiagnostics(diags []Diagnostic) {
	sort.SliceStable(diags, func(i, j int) bool {
		if diags[i].Path != diags[j].Path {
			return diags[i].Path < diags[j].Path
		}
		if diags[i].Line != diags[j].Line {
			return diags[i].Line < diags[j].Line
		}
		if diags[i].Severity != diags[j].Severity {
			return diags[i].Severity == SeverityError
		}
		if diags[i].Code != diags[j].Code {
			return diags[i].Code < diags[j].Code
		}
		return diags[i].Message < diags[j].Message
	})
}
