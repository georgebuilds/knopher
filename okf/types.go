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

	scanned bool
}

func (d *Document) setScan(res mdscan.Result) {
	d.Scan = res
	d.scanned = true
	if d.Concept != nil {
		d.Concept.Scan = res
	}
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
//
// Doc points to the owning Document. RawBytes, BodyStart, BodyStartLine,
// Frontmatter, and Scan are preserved as v0.3.x compatibility mirrors that
// share Doc's backing storage without duplicating slice or AST allocations.
type Concept struct {
	Doc                  *Document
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
//
// New callers should prefer the read-only accessor methods (Document, Concept,
// DocumentList, ConceptList, AllDiagnostics, OutboundEdges, InboundEdges,
// DocOutboundEdges, DocInboundEdges, ConceptEdges, AllDocEdges, HasFile,
// HasDir, CanonicalPath) as the v1.0-ready API surface. Exported struct fields
// remain populated for v0.3.x compatibility.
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

	// Internal pipeline state retained to support non-mutating Revalidate and
	// zero-disk-I/O WithFile dry-runs.
	skipBodyScan      bool
	noPolicy          bool
	maxFileBytes      int64
	bundlePolicy      Policy
	callerPolicy      Policy
	walkDiags         []Diagnostic
	docParseDiags     map[string][]Diagnostic
	policyParseDiags  []Diagnostic
	graphDiags        []Diagnostic
	rawDiagnostics    []Diagnostic
	hasRawDiagnostics bool
}

// Document returns the bundle document at canonical bundle-relative slash path.
func (b *Bundle) Document(relPath string) (*Document, bool) {
	if b == nil {
		return nil, false
	}
	doc, ok := b.DocByPath[relPath]
	return doc, ok
}

// Concept returns the concept at canonical bundle-relative slash path.
func (b *Bundle) Concept(relPath string) (*Concept, bool) {
	if b == nil {
		return nil, false
	}
	c, ok := b.ConceptByPath[relPath]
	return c, ok
}

// DocumentList returns a defensive copy of all loaded documents sorted by Path.
func (b *Bundle) DocumentList() []*Document {
	if b == nil || len(b.Docs) == 0 {
		return nil
	}
	out := make([]*Document, len(b.Docs))
	copy(out, b.Docs)
	return out
}

// ConceptList returns a defensive copy of all loaded concepts sorted by Path.
func (b *Bundle) ConceptList() []*Concept {
	if b == nil || len(b.Concepts) == 0 {
		return nil
	}
	out := make([]*Concept, len(b.Concepts))
	copy(out, b.Concepts)
	return out
}

// AllDiagnostics returns a defensive copy of the bundle's sorted diagnostics.
func (b *Bundle) AllDiagnostics() []Diagnostic {
	if b == nil || len(b.Diagnostics) == 0 {
		return nil
	}
	out := make([]Diagnostic, len(b.Diagnostics))
	copy(out, b.Diagnostics)
	return out
}

// ConceptEdges returns a defensive copy of all deduplicated concept-to-concept edges.
func (b *Bundle) ConceptEdges() []Edge {
	if b == nil || len(b.Edges) == 0 {
		return nil
	}
	out := make([]Edge, len(b.Edges))
	copy(out, b.Edges)
	return out
}

// AllDocEdges returns a defensive copy of all deduplicated document-level edges.
func (b *Bundle) AllDocEdges() []Edge {
	if b == nil || len(b.DocEdges) == 0 {
		return nil
	}
	out := make([]Edge, len(b.DocEdges))
	copy(out, b.DocEdges)
	return out
}

// OutboundEdges returns a defensive copy of outbound concept-to-concept edges from conceptPath.
func (b *Bundle) OutboundEdges(conceptPath string) []Edge {
	if b == nil || len(b.Outbound[conceptPath]) == 0 {
		return nil
	}
	src := b.Outbound[conceptPath]
	out := make([]Edge, len(src))
	copy(out, src)
	return out
}

// InboundEdges returns a defensive copy of inbound concept-to-concept edges pointing to conceptPath.
func (b *Bundle) InboundEdges(conceptPath string) []Edge {
	if b == nil || len(b.Inbound[conceptPath]) == 0 {
		return nil
	}
	src := b.Inbound[conceptPath]
	out := make([]Edge, len(src))
	copy(out, src)
	return out
}

// DocOutboundEdges returns a defensive copy of outbound document-level edges from docPath.
func (b *Bundle) DocOutboundEdges(docPath string) []Edge {
	if b == nil || len(b.DocOutbound[docPath]) == 0 {
		return nil
	}
	src := b.DocOutbound[docPath]
	out := make([]Edge, len(src))
	copy(out, src)
	return out
}

// DocInboundEdges returns a defensive copy of inbound document-level edges pointing to docPath.
func (b *Bundle) DocInboundEdges(docPath string) []Edge {
	if b == nil || len(b.DocInbound[docPath]) == 0 {
		return nil
	}
	src := b.DocInbound[docPath]
	out := make([]Edge, len(src))
	copy(out, src)
	return out
}

// HasFile reports whether relPath exists as a regular file in the bundle's
// case-sensitive inventory.
func (b *Bundle) HasFile(relPath string) bool {
	if b == nil {
		return false
	}
	return b.Files[relPath]
}

// HasDir reports whether relPath exists as a directory in the bundle's
// case-sensitive inventory.
func (b *Bundle) HasDir(relPath string) bool {
	if b == nil {
		return false
	}
	return b.Dirs[relPath]
}

// CanonicalPath resolves relPath through the bundle's deduplicated symlink map
// if present, returning relPath unchanged otherwise.
func (b *Bundle) CanonicalPath(relPath string) string {
	if b == nil {
		return relPath
	}
	if canon, ok := b.SymlinkToCanonical[relPath]; ok {
		return canon
	}
	return relPath
}

// HasErrors reports whether any diagnostic has SeverityError.
func (b *Bundle) HasErrors() bool {
	if b == nil {
		return false
	}
	for _, d := range b.Diagnostics {
		if d.Severity == SeverityError {
			return true
		}
	}
	return false
}

// DiagnosticCounts returns counts of error and warning diagnostics.
func (b *Bundle) DiagnosticCounts() (errs, warns int) {
	if b == nil {
		return 0, 0
	}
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
		raw := c.RawBytes
		bodyStart := c.BodyStart
		bodyStartLine := c.BodyStartLine
		if c.Doc != nil {
			raw = c.Doc.RawBytes
			bodyStart = c.Doc.BodyStart
			bodyStartLine = c.Doc.BodyStartLine
		}
		body := ""
		if bodyStart < len(raw) {
			body = string(raw[bodyStart:])
		}
		docs = append(docs, search.Document{
			Source:        source,
			Path:          c.Path,
			Title:         c.DisplayTitle(),
			Type:          c.Type,
			Description:   c.Description,
			Tags:          c.Tags,
			Body:          body,
			BodyStartLine: bodyStartLine,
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
