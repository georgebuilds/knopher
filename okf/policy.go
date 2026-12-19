package okf

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/georgebuilds/knopher/frontmatter"
	"github.com/georgebuilds/knopher/mdscan"
)

// RuleLevel configures whether a validation rule is inherited, disabled, or
// emitted at an explicit severity.
type RuleLevel string

const (
	// RuleUnset leaves a rule unconfigured so it inherits its base or default behavior.
	RuleUnset RuleLevel = ""
	// RuleOff disables an opt-in rule or suppresses diagnostics with its code.
	RuleOff RuleLevel = "off"
	// RuleWarning enables an opt-in rule at warning severity or downgrades an error diagnostic to warning.
	RuleWarning RuleLevel = "warning"
	// RuleError enables an opt-in rule at error severity or escalates a warning diagnostic to error.
	RuleError RuleLevel = "error"
)

// IsSet reports whether r explicitly configures a rule level.
func (r RuleLevel) IsSet() bool {
	return r != RuleUnset
}

// Enabled reports whether r enables a rule (warning or error).
func (r RuleLevel) Enabled() bool {
	return r == RuleWarning || r == RuleError
}

// Severity returns the diagnostic Severity selected by r, falling back to
// defaultSev when r is unset or off.
func (r RuleLevel) Severity(defaultSev Severity) Severity {
	switch r {
	case RuleError:
		return SeverityError
	case RuleWarning:
		return SeverityWarning
	default:
		return defaultSev
	}
}

// ParseRuleLevel parses a case-insensitive rule level string ("off", "warning",
// or "error").
func ParseRuleLevel(raw string) (RuleLevel, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(RuleOff):
		return RuleOff, true
	case string(RuleWarning):
		return RuleWarning, true
	case string(RuleError):
		return RuleError, true
	default:
		return RuleUnset, false
	}
}

// Policy defines opt-in, repo-agnostic editorial validation rules and per-rule
// tri-state severity overrides.
//
// Rules may come from `x-knopher:` in bundle-root index.md (unless NoPolicy is
// set) and/or explicit caller options. External Markdown link checks stay
// strictly outside Policy via CheckExternalLinks so untrusted bundles can never
// trigger reads outside the bundle root.
type Policy struct {
	RequireVersion    string
	RequireRootFields []string
	RequireFields     []string
	ForbidFields      []string
	RequireHeadings   []string

	// Legacy boolean toggles (preserved for v0.3.x compatibility).
	// Setting a boolean field to true enables the corresponding check at its
	// default severity unless overridden in Rules.
	RequireExtensionPrefix bool
	CheckOrphans           bool
	CheckIndexCoverage     bool
	WarnNonConcepts        bool
	FailOnUnresolved       bool
	CheckStale             bool

	// Rules maps diagnostic rule codes (such as CodePolicyOrphan,
	// CodeUnresolvedLink, or CodeStaleConcept) to explicit tri-state overrides
	// (RuleOff, RuleWarning, RuleError). Entries in Rules take precedence over
	// legacy boolean fields during MergePolicy and evaluation.
	Rules map[string]RuleLevel
}

// SetRule sets or clears an explicit tri-state RuleLevel override for code on p.
func (p *Policy) SetRule(code string, level RuleLevel) {
	if p == nil || code == "" {
		return
	}
	if !level.IsSet() {
		delete(p.Rules, code)
		return
	}
	if p.Rules == nil {
		p.Rules = make(map[string]RuleLevel)
	}
	p.Rules[code] = level
}

// RuleLevel returns the effective RuleLevel configured on p for code,
// accounting for both legacy boolean toggles and explicit Rules overrides.
func (p Policy) RuleLevel(code string) RuleLevel {
	rules := p.normalizedRules()
	return rules[code]
}

// ApplyRuleOverrides returns a new diagnostic slice with p's configured rule
// overrides applied (suppressing RuleOff codes and overriding severities for
// RuleWarning / RuleError).
func (p Policy) ApplyRuleOverrides(diags []Diagnostic) []Diagnostic {
	return applyRuleOverrides(diags, p.normalizedRules())
}

// unresolvedRuleCodes lists the diagnostic codes escalated by FailOnUnresolved.
var unresolvedRuleCodes = []string{
	CodeUnresolvedLink,
	CodeUnresolvedFragment,
	CodeUnresolvedPath,
	CodeDanglingSupersededBy,
}

type boolRuleBinding struct {
	key        string
	code       string
	defaultSev Severity
	get        func(Policy) bool
	set        func(*Policy, bool)
}

var optInBoolBindings = []boolRuleBinding{
	{
		key:        "require_extension_prefix",
		code:       CodePolicyUnprefixedExtensionKey,
		defaultSev: SeverityWarning,
		get:        func(p Policy) bool { return p.RequireExtensionPrefix },
		set:        func(p *Policy, v bool) { p.RequireExtensionPrefix = v },
	},
	{
		key:        "check_orphans",
		code:       CodePolicyOrphan,
		defaultSev: SeverityWarning,
		get:        func(p Policy) bool { return p.CheckOrphans },
		set:        func(p *Policy, v bool) { p.CheckOrphans = v },
	},
	{
		key:        "check_index_coverage",
		code:       CodePolicyUnindexedConcept,
		defaultSev: SeverityWarning,
		get:        func(p Policy) bool { return p.CheckIndexCoverage },
		set:        func(p *Policy, v bool) { p.CheckIndexCoverage = v },
	},
	{
		key:        "warn_non_concepts",
		code:       CodePolicyNonConcept,
		defaultSev: SeverityWarning,
		get:        func(p Policy) bool { return p.WarnNonConcepts },
		set:        func(p *Policy, v bool) { p.WarnNonConcepts = v },
	},
	{
		key:        "check_stale",
		code:       CodeStaleConcept,
		defaultSev: SeverityWarning,
		get:        func(p Policy) bool { return p.CheckStale },
		set:        func(p *Policy, v bool) { p.CheckStale = v },
	},
}

var allRuleCodes = []string{
	frontmatter.CodeUnterminated,
	frontmatter.CodeDuplicateKey,
	frontmatter.CodeUnsupportedYAML,
	frontmatter.CodeNotMapping,
	frontmatter.CodeSyntaxError,

	CodeLogFrontmatter,
	CodeLogDateHeading,
	CodeLogDateOrder,
	CodeSubdirIndexFrontmatter,
	CodeMissingType,
	CodeMissingRequiredField,
	CodeMissingRuntime,
	CodeNonStringField,
	CodeScalarTags,
	CodeInvalidActor,
	CodeInvalidTimestamp,
	CodeGeneratedDateOnly,
	CodeUnknownStatus,
	CodeStaleConcept,
	CodeSupersededNotDeprecated,
	CodeDanglingSupersededBy,
	CodeSupersededCycle,
	CodeUnresolvedLink,
	CodeUnresolvedFragment,
	CodeUnresolvedPath,
	CodeInvalidURI,
	CodeSymlinkDirSkipped,
	CodeSymlinkEscaping,
	CodeSymlinkBroken,
	CodeCaseCollision,
	CodeAttestationIncomplete,
	CodeFileTooLarge,
	CodeUnsupportedVersion,
	CodeInvalidPolicy,
	CodeUnknownPolicyKey,
	CodeIOError,

	CodePolicyVersionMismatch,
	CodePolicyMissingRootField,
	CodePolicyMissingField,
	CodePolicyForbiddenField,
	CodePolicyMissingHeading,
	CodePolicyUnprefixedExtensionKey,
	CodePolicyOrphan,
	CodePolicyUnindexedConcept,
	CodePolicyNonConcept,
	CodePolicyExternalBrokenLink,
	CodePolicyExternalBrokenFragment,
}

var knownRuleCodeSet = buildKnownRuleCodeSet()

func buildKnownRuleCodeSet() map[string]bool {
	m := make(map[string]bool, len(allRuleCodes))
	for _, c := range allRuleCodes {
		m[c] = true
	}
	return m
}

// IsKnownRuleCode reports whether code is a recognized okf/* or policy/* rule code.
func IsKnownRuleCode(code string) bool {
	return knownRuleCodeSet[code]
}

// KnownRuleCodes returns a sorted list of all recognized diagnostic rule codes.
func KnownRuleCodes() []string {
	out := make([]string, len(allRuleCodes))
	copy(out, allRuleCodes)
	sort.Strings(out)
	return out
}

type policyKeyKind int

const (
	policyKeyString policyKeyKind = iota
	policyKeyStringList
	policyKeyBool
	policyKeyRulesMap
)

type policyKeySpec struct {
	name string
	kind policyKeyKind
}

var policySchema = []policyKeySpec{
	{name: "require_version", kind: policyKeyString},
	{name: "require_root_fields", kind: policyKeyStringList},
	{name: "require_fields", kind: policyKeyStringList},
	{name: "forbid_fields", kind: policyKeyStringList},
	{name: "require_headings", kind: policyKeyStringList},
	{name: "require_extension_prefix", kind: policyKeyBool},
	{name: "check_orphans", kind: policyKeyBool},
	{name: "check_index_coverage", kind: policyKeyBool},
	{name: "warn_non_concepts", kind: policyKeyBool},
	{name: "fail_on_unresolved", kind: policyKeyBool},
	{name: "check_stale", kind: policyKeyBool},
	{name: "rules", kind: policyKeyRulesMap},
}

var knownPolicyKeys = buildKnownPolicyKeys()

func buildKnownPolicyKeys() map[string]policyKeyKind {
	m := make(map[string]policyKeyKind, len(policySchema))
	for _, spec := range policySchema {
		m[spec.name] = spec.kind
	}
	return m
}

// forbiddenPolicyKeys names host-only CLI/library options that must never be
// honored when declared inside bundle-controlled x-knopher frontmatter.
var forbiddenPolicyKeys = map[string]string{
	"check_links_from": "x-knopher.check_links_from is forbidden in bundle policy (external link checks are host-only via CheckExternalLinks / --check-links-from)",
}

// ParsePolicy reads and validates optional `x-knopher:` policy metadata from
// doc (typically bundle-root index.md), returning the parsed Policy and any
// policy diagnostics (such as okf/unknown-policy-key or okf/invalid-policy).
func ParsePolicy(doc *Document) (Policy, []Diagnostic) {
	if doc == nil || doc.Frontmatter == nil {
		return Policy{}, nil
	}
	docPath := doc.Path
	if docPath == "" {
		docPath = "index.md"
	}
	return parsePolicyFromNode(docPath, doc.Frontmatter)
}

// ParsePolicyFromRootIndex reads optional `x-knopher:` policy metadata from
// bundle-root index.md frontmatter without returning diagnostics. New callers
// should prefer ParsePolicy to surface misconfigured x-knopher keys and types.
func ParsePolicyFromRootIndex(root *frontmatter.Node) Policy {
	p, _ := parsePolicyFromNode("index.md", root)
	return p
}

func isNullNode(n *frontmatter.Node) bool {
	return n == nil || n.Kind == frontmatter.KindNull || (n.Kind == frontmatter.KindScalar && n.ScalarKind == frontmatter.ScalarNull)
}

func parsePolicyFromNode(docPath string, root *frontmatter.Node) (Policy, []Diagnostic) {
	var p Policy
	if root == nil || root.Kind != frontmatter.KindMapping {
		return p, nil
	}
	xkEntry, hasXK := root.Lookup("x-knopher")
	if !hasXK || isNullNode(xkEntry.Value) {
		return p, nil
	}
	xk := xkEntry.Value
	if xk.Kind != frontmatter.KindMapping {
		return p, []Diagnostic{{
			Code:     CodeInvalidPolicy,
			Severity: SeverityWarning,
			Path:     docPath,
			Line:     xkEntry.KeyLine,
			Message:  fmt.Sprintf("x-knopher must be a YAML mapping, found %s", xk.TypeName()),
		}}
	}

	var diags []Diagnostic
	addDiag := func(code string, line int, msg string) {
		diags = append(diags, Diagnostic{
			Code:     code,
			Severity: SeverityWarning,
			Path:     docPath,
			Line:     line,
			Message:  msg,
		})
	}

	// First pass: validate every key and parse scalar/list/bool fields so
	// explicit `rules:` entries can be applied last regardless of YAML key order.
	var rulesEntry *frontmatter.MapEntry
	for i := range xk.Entries {
		e := &xk.Entries[i]
		if reason, forbidden := forbiddenPolicyKeys[e.Key]; forbidden {
			addDiag(CodeInvalidPolicy, e.KeyLine, reason)
			continue
		}
		kind, known := knownPolicyKeys[e.Key]
		if !known {
			addDiag(CodeUnknownPolicyKey, e.KeyLine, fmt.Sprintf("unknown x-knopher policy key %q", e.Key))
			continue
		}

		switch kind {
		case policyKeyString:
			if v, ok := e.Value.AsString(); ok {
				trimmed := strings.TrimSpace(v)
				if trimmed == "" {
					addDiag(CodeInvalidPolicy, e.KeyLine, fmt.Sprintf("x-knopher.%s must be a non-empty string", e.Key))
					continue
				}
				if e.Key == "require_version" {
					p.RequireVersion = trimmed
				}
			} else {
				addDiag(CodeInvalidPolicy, e.KeyLine, fmt.Sprintf("x-knopher.%s must be a quoted string, found %s", e.Key, e.Value.TypeName()))
			}

		case policyKeyStringList:
			vals := parsePolicyStringList(docPath, e, &diags)
			switch e.Key {
			case "require_root_fields":
				p.RequireRootFields = vals
			case "require_fields":
				p.RequireFields = vals
			case "forbid_fields":
				p.ForbidFields = vals
			case "require_headings":
				p.RequireHeadings = vals
			}

		case policyKeyBool:
			if e.Value == nil || e.Value.Kind != frontmatter.KindScalar || e.Value.ScalarKind != frontmatter.ScalarBool {
				addDiag(CodeInvalidPolicy, e.KeyLine, fmt.Sprintf("x-knopher.%s must be a boolean, found %s", e.Key, e.Value.TypeName()))
				continue
			}
			val := e.Value.BoolVal
			if e.Key == "fail_on_unresolved" {
				p.FailOnUnresolved = val
				lvl := RuleWarning
				if val {
					lvl = RuleError
				}
				for _, code := range unresolvedRuleCodes {
					p.SetRule(code, lvl)
				}
				continue
			}
			for _, b := range optInBoolBindings {
				if b.key == e.Key {
					b.set(&p, val)
					if val {
						p.SetRule(b.code, RuleWarning)
					} else {
						p.SetRule(b.code, RuleOff)
					}
					break
				}
			}

		case policyKeyRulesMap:
			rulesEntry = e
		}
	}

	// Second pass: apply explicit `rules:` overrides on top of boolean shortcuts.
	if rulesEntry != nil && !isNullNode(rulesEntry.Value) {
		if rulesEntry.Value.Kind != frontmatter.KindMapping {
			addDiag(CodeInvalidPolicy, rulesEntry.KeyLine, fmt.Sprintf("x-knopher.rules must be a YAML mapping, found %s", rulesEntry.Value.TypeName()))
		} else {
			for i := range rulesEntry.Value.Entries {
				re := &rulesEntry.Value.Entries[i]
				if !IsKnownRuleCode(re.Key) {
					addDiag(CodeUnknownPolicyKey, re.KeyLine, fmt.Sprintf("unknown rule code %q in x-knopher.rules", re.Key))
					continue
				}
				rawLvl, ok := re.Value.AsString()
				if !ok {
					addDiag(CodeInvalidPolicy, re.KeyLine, fmt.Sprintf("x-knopher.rules.%s must be a string (off, warning, or error), found %s", re.Key, re.Value.TypeName()))
					continue
				}
				lvl, valid := ParseRuleLevel(rawLvl)
				if !valid {
					addDiag(CodeInvalidPolicy, re.KeyLine, fmt.Sprintf("invalid level %q for x-knopher.rules.%s (expected off, warning, or error)", rawLvl, re.Key))
					continue
				}
				if lvl == RuleOff && (re.Key == CodeInvalidPolicy || re.Key == CodeUnknownPolicyKey) {
					addDiag(CodeInvalidPolicy, re.KeyLine, fmt.Sprintf("x-knopher.rules cannot disable %s", re.Key))
					continue
				}
				if lvl != RuleError && (re.Key == CodeIOError || re.Key == CodeFileTooLarge) {
					addDiag(CodeInvalidPolicy, re.KeyLine, fmt.Sprintf("x-knopher.rules cannot weaken %s to %s", re.Key, lvl))
					continue
				}
				p.SetRule(re.Key, lvl)
			}
		}
	}

	syncLegacyPolicyBools(&p, p.normalizedRules())
	return p, diags
}

func parsePolicyStringList(docPath string, e *frontmatter.MapEntry, diags *[]Diagnostic) []string {
	if isNullNode(e.Value) {
		return nil
	}
	if e.Value.Kind != frontmatter.KindSequence {
		*diags = append(*diags, Diagnostic{
			Code:     CodeInvalidPolicy,
			Severity: SeverityWarning,
			Path:     docPath,
			Line:     e.KeyLine,
			Message:  fmt.Sprintf("x-knopher.%s must be a YAML list of strings, found %s", e.Key, e.Value.TypeName()),
		})
		return nil
	}
	var out []string
	for _, item := range e.Value.Items {
		s, ok := item.AsString()
		if !ok {
			line := item.Line
			if line == 0 {
				line = e.KeyLine
			}
			*diags = append(*diags, Diagnostic{
				Code:     CodeInvalidPolicy,
				Severity: SeverityWarning,
				Path:     docPath,
				Line:     line,
				Message:  fmt.Sprintf("x-knopher.%s entries must be strings, found %s", e.Key, item.TypeName()),
			})
			continue
		}
		trimmed := strings.TrimSpace(s)
		if trimmed == "" {
			line := item.Line
			if line == 0 {
				line = e.KeyLine
			}
			*diags = append(*diags, Diagnostic{
				Code:     CodeInvalidPolicy,
				Severity: SeverityWarning,
				Path:     docPath,
				Line:     line,
				Message:  fmt.Sprintf("x-knopher.%s entries must be non-empty strings", e.Key),
			})
			continue
		}
		out = append(out, trimmed)
	}
	return out
}

// normalizedRules materializes a fresh map combining legacy boolean toggles
// with explicit Rules overrides on p (with explicit Rules taking precedence).
func (p Policy) normalizedRules() map[string]RuleLevel {
	rules := make(map[string]RuleLevel, len(p.Rules)+len(optInBoolBindings)+len(unresolvedRuleCodes))
	for _, b := range optInBoolBindings {
		if b.get(p) {
			rules[b.code] = RuleWarning
		}
	}
	if p.FailOnUnresolved {
		for _, code := range unresolvedRuleCodes {
			rules[code] = RuleError
		}
	}
	for code, lvl := range p.Rules {
		if lvl.IsSet() {
			rules[code] = lvl
		}
	}
	return rules
}

func syncLegacyPolicyBools(p *Policy, rules map[string]RuleLevel) {
	for _, b := range optInBoolBindings {
		b.set(p, rules[b.code].Enabled())
	}
	allUnresolvedErr := len(unresolvedRuleCodes) > 0
	for _, code := range unresolvedRuleCodes {
		if rules[code] != RuleError {
			allUnresolvedErr = false
			break
		}
	}
	p.FailOnUnresolved = allUnresolvedErr
}

// MergePolicy overlays caller/CLI policy options onto a base (bundle-declared)
// policy. Explicit tri-state entries in overlay.Rules can disable (RuleOff),
// downgrade (RuleWarning), or escalate (RuleError) individual rules from base
// without disabling the rest of the bundle policy.
func MergePolicy(base, overlay Policy) Policy {
	out := Policy{
		RequireVersion:    base.RequireVersion,
		RequireRootFields: appendUniqueStrings(nil, base.RequireRootFields),
		RequireFields:     appendUniqueStrings(nil, base.RequireFields),
		ForbidFields:      appendUniqueStrings(nil, base.ForbidFields),
		RequireHeadings:   appendUniqueStrings(nil, base.RequireHeadings),
	}
	if overlay.RequireVersion != "" {
		out.RequireVersion = overlay.RequireVersion
	}
	out.RequireRootFields = appendUniqueStrings(out.RequireRootFields, overlay.RequireRootFields)
	out.RequireFields = appendUniqueStrings(out.RequireFields, overlay.RequireFields)
	out.ForbidFields = appendUniqueStrings(out.ForbidFields, overlay.ForbidFields)
	out.RequireHeadings = appendUniqueStrings(out.RequireHeadings, overlay.RequireHeadings)

	mergedRules := base.normalizedRules()

	// Apply overlay legacy boolean enables without accidentally downgrading an
	// already-escalated RuleError from base.
	for _, b := range optInBoolBindings {
		if b.get(overlay) && !mergedRules[b.code].Enabled() {
			mergedRules[b.code] = RuleWarning
		}
	}
	if overlay.FailOnUnresolved {
		for _, code := range unresolvedRuleCodes {
			mergedRules[code] = RuleError
		}
	}

	// Explicit overlay.Rules always win (enable, disable, downgrade, or escalate).
	for code, lvl := range overlay.Rules {
		if lvl.IsSet() {
			mergedRules[code] = lvl
		}
	}

	if len(mergedRules) > 0 {
		out.Rules = mergedRules
	}
	syncLegacyPolicyBools(&out, mergedRules)
	return out
}

func cloneStringSlice(s []string) []string {
	if s == nil {
		return nil
	}
	cp := make([]string, len(s))
	copy(cp, s)
	return cp
}

func clonePolicy(p Policy) Policy {
	cp := p
	cp.RequireRootFields = cloneStringSlice(p.RequireRootFields)
	cp.RequireFields = cloneStringSlice(p.RequireFields)
	cp.ForbidFields = cloneStringSlice(p.ForbidFields)
	cp.RequireHeadings = cloneStringSlice(p.RequireHeadings)
	if p.Rules != nil {
		cp.Rules = make(map[string]RuleLevel, len(p.Rules))
		for k, v := range p.Rules {
			cp.Rules[k] = v
		}
	}
	return cp
}

func appendUniqueStrings(base, extra []string) []string {
	seen := make(map[string]bool, len(base)+len(extra))
	var out []string
	for _, s := range base {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	for _, s := range extra {
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func applyRuleOverrides(diags []Diagnostic, rules map[string]RuleLevel) []Diagnostic {
	if len(rules) == 0 || len(diags) == 0 {
		return diags
	}
	out := make([]Diagnostic, 0, len(diags))
	for _, d := range diags {
		if lvl, ok := rules[d.Code]; ok && lvl.IsSet() {
			if lvl == RuleOff {
				continue
			}
			d.Severity = lvl.Severity(d.Severity)
		}
		out = append(out, d)
	}
	return out
}

// Revalidate re-evaluates policy checks and stale_after deadlines against b
// without mutating b (b.Diagnostics, b.EffectivePolicy, b.AsOf, and
// Concept.Stale remain unchanged).
//
// Evaluation starts from b's pre-policy conformance diagnostics so previous
// rule suppressions or severity escalations on b do not mask rules under
// policy. When asOf is zero, b.AsOf is used (falling back to time.Now().UTC()
// if b.AsOf is also zero). If b was loaded with LoadOptions{SkipBodyScan: true},
// body-dependent policy checks (policy/missing-heading, policy/orphan, and
// policy/unindexed-concept) are skipped while frontmatter, staleness, and
// per-rule overrides still run.
func (b *Bundle) Revalidate(policy Policy, asOf time.Time) []Diagnostic {
	if b == nil {
		return nil
	}
	if asOf.IsZero() {
		if !b.AsOf.IsZero() {
			asOf = b.AsOf.UTC()
		} else {
			asOf = time.Now().UTC()
		}
	} else {
		asOf = asOf.UTC()
	}
	return b.evaluatePolicy(policy, asOf)
}

// applyPolicy evaluates all opt-in policy checks and per-rule severity
// overrides on b using b.EffectivePolicy and b.AsOf.
func (b *Bundle) applyPolicy() {
	b.Diagnostics = b.evaluatePolicy(b.EffectivePolicy, b.AsOf)
}

// evaluatePolicy runs Phase (f) without mutating b, returning a fresh sorted
// diagnostic slice.
func (b *Bundle) evaluatePolicy(p Policy, asOf time.Time) []Diagnostic {
	base := b.rawDiagnostics
	if !b.hasRawDiagnostics {
		base = b.Diagnostics
	}
	diags := make([]Diagnostic, len(base))
	copy(diags, base)

	rules := p.normalizedRules()

	// 1. Opt-in --check-stale: emit okf/stale-concept for valid stale concepts (decoupled from default validate).
	if lvl := rules[CodeStaleConcept]; lvl.Enabled() {
		sev := lvl.Severity(SeverityWarning)
		for _, c := range b.Concepts {
			if c.StaleMalformed {
				continue
			}
			isStale := c.Stale
			if !asOf.IsZero() && c.StaleAfter != nil {
				isStale = !asOf.Before(*c.StaleAfter)
			}
			if isStale {
				line := 1
				if c.Frontmatter != nil {
					if e, ok := c.Frontmatter.Lookup("stale_after"); ok {
						line = e.KeyLine
					}
				}
				msg := "concept is stale"
				if c.StaleAfter != nil {
					msg = fmt.Sprintf("concept is stale (as-of %s >= stale_after %s)", asOf.Format(time.RFC3339), c.StaleAfter.Format(time.RFC3339))
				}
				diags = append(diags, Diagnostic{
					Code:     CodeStaleConcept,
					Severity: sev,
					Path:     c.Path,
					Line:     line,
					Message:  msg,
				})
			}
		}
	}

	rootIdx := b.DocByPath["index.md"]

	// 2. --require-version: require bundle-root index.md declaring exact okf_version.
	if p.RequireVersion != "" && rules[CodePolicyVersionMismatch] != RuleOff {
		sev := rules[CodePolicyVersionMismatch].Severity(SeverityError)
		if rootIdx == nil {
			diags = append(diags, Diagnostic{
				Code:     CodePolicyVersionMismatch,
				Severity: sev,
				Path:     ".",
				Message:  fmt.Sprintf("bundle root index.md is required to declare okf_version: %q", p.RequireVersion),
			})
		} else if !rootIdx.HasFrontmatter || rootIdx.Frontmatter == nil {
			diags = append(diags, Diagnostic{
				Code:     CodePolicyVersionMismatch,
				Severity: sev,
				Path:     "index.md",
				Line:     1,
				Message:  fmt.Sprintf("index.md must declare okf_version: %q", p.RequireVersion),
			})
		} else {
			verNode, verLine, found := rootIdx.Frontmatter.LookupPath("okf_version")
			verStr, isStr := verNode.AsString()
			if !found || !isStr || strings.TrimSpace(verStr) != p.RequireVersion {
				if verLine == 0 {
					verLine = 1
				}
				diags = append(diags, Diagnostic{
					Code:     CodePolicyVersionMismatch,
					Severity: sev,
					Path:     "index.md",
					Line:     verLine,
					Message:  fmt.Sprintf("okf_version must be quoted string %q", p.RequireVersion),
				})
			}
		}
	}

	// 3. --require-root-field: require fields on bundle-root index.md.
	if len(p.RequireRootFields) > 0 && rules[CodePolicyMissingRootField] != RuleOff {
		sev := rules[CodePolicyMissingRootField].Severity(SeverityWarning)
		for _, field := range p.RequireRootFields {
			if rootIdx == nil || rootIdx.Frontmatter == nil {
				diags = append(diags, Diagnostic{
					Code:     CodePolicyMissingRootField,
					Severity: sev,
					Path:     "index.md",
					Line:     1,
					Message:  fmt.Sprintf("bundle root index.md is missing required field %q", field),
				})
				continue
			}
			n, _, ok := rootIdx.Frontmatter.LookupPath(field)
			if !ok || n.IsEmpty() {
				diags = append(diags, Diagnostic{
					Code:     CodePolicyMissingRootField,
					Severity: sev,
					Path:     "index.md",
					Line:     1,
					Message:  fmt.Sprintf("bundle root index.md is missing required field %q", field),
				})
			}
		}
	}

	// 4. --require-extension-prefix on root index.md.
	extPrefixLvl := rules[CodePolicyUnprefixedExtensionKey]
	if extPrefixLvl.Enabled() && rootIdx != nil && rootIdx.Frontmatter != nil {
		sev := extPrefixLvl.Severity(SeverityWarning)
		for _, e := range rootIdx.Frontmatter.Entries {
			if !knownRootIndexKeys[e.Key] && !strings.HasPrefix(e.Key, "x-") {
				diags = append(diags, Diagnostic{
					Code:     CodePolicyUnprefixedExtensionKey,
					Severity: sev,
					Path:     "index.md",
					Line:     e.KeyLine,
					Message:  fmt.Sprintf("unknown bundle metadata key %q should use an x- extension prefix", e.Key),
				})
			}
		}
	}

	// 5. --warn-non-concepts: warn on non-reserved .md files without frontmatter/type.
	if lvl := rules[CodePolicyNonConcept]; lvl.Enabled() {
		sev := lvl.Severity(SeverityWarning)
		for _, doc := range b.Docs {
			if doc.Kind == DocOther && !doc.ParseErr {
				// Avoid duplicating okf/non-string-field if type was present with wrong type.
				if doc.Frontmatter != nil {
					if tn := doc.Frontmatter.Get("type"); tn != nil && !tn.IsEmpty() {
						if _, ok := tn.AsString(); !ok {
							continue
						}
					}
				}
				diags = append(diags, Diagnostic{
					Code:     CodePolicyNonConcept,
					Severity: sev,
					Path:     doc.Path,
					Line:     1,
					Message:  "Markdown file is not a concept (missing frontmatter or 'type')",
				})
			}
		}
	}

	// Parse --require-heading specs once (body-scan-dependent; skipped when b.skipBodyScan is true).
	type headingReq struct {
		level int // 0 means any level
		text  string
		raw   string
	}
	var headingReqs []headingReq
	if !b.skipBodyScan && rules[CodePolicyMissingHeading] != RuleOff {
		for _, raw := range p.RequireHeadings {
			lvl := 0
			txt := strings.TrimSpace(raw)
			if strings.HasPrefix(txt, "#") {
				n := 0
				for n < len(txt) && txt[n] == '#' && n < 6 {
					n++
				}
				if n > 0 && n < len(txt) && (txt[n] == ' ' || txt[n] == '\t') {
					lvl = n
					txt = strings.TrimSpace(txt[n:])
				}
			}
			if txt != "" {
				headingReqs = append(headingReqs, headingReq{level: lvl, text: txt, raw: raw})
			}
		}
	}

	// 6. Per-concept policy checks.
	missingFieldSev := rules[CodePolicyMissingField].Severity(SeverityWarning)
	forbidFieldSev := rules[CodePolicyForbiddenField].Severity(SeverityError)
	missingHeadingSev := rules[CodePolicyMissingHeading].Severity(SeverityWarning)
	extPrefixSev := extPrefixLvl.Severity(SeverityWarning)
	orphanLvl := rules[CodePolicyOrphan]
	orphanSev := orphanLvl.Severity(SeverityWarning)

	for _, c := range b.Concepts {
		if rules[CodePolicyMissingField] != RuleOff {
			for _, field := range p.RequireFields {
				n, _, ok := c.Frontmatter.LookupPath(field)
				if !ok || n.IsEmpty() {
					diags = append(diags, Diagnostic{
						Code:     CodePolicyMissingField,
						Severity: missingFieldSev,
						Path:     c.Path,
						Line:     1,
						Message:  fmt.Sprintf("missing required frontmatter field %q", field),
					})
				}
			}
		}

		if rules[CodePolicyForbiddenField] != RuleOff {
			for _, field := range p.ForbidFields {
				if _, line, ok := c.Frontmatter.LookupPath(field); ok {
					diags = append(diags, Diagnostic{
						Code:     CodePolicyForbiddenField,
						Severity: forbidFieldSev,
						Path:     c.Path,
						Line:     line,
						Message:  fmt.Sprintf("forbidden frontmatter field %q is present", field),
					})
				}
			}
		}

		if extPrefixLvl.Enabled() && c.Frontmatter != nil {
			for _, e := range c.Frontmatter.Entries {
				if !knownConceptKeys[e.Key] && !strings.HasPrefix(e.Key, "x-") {
					diags = append(diags, Diagnostic{
						Code:     CodePolicyUnprefixedExtensionKey,
						Severity: extPrefixSev,
						Path:     c.Path,
						Line:     e.KeyLine,
						Message:  fmt.Sprintf("unknown frontmatter key %q should use an x- extension prefix", e.Key),
					})
				}
			}
		}

		if !b.skipBodyScan {
			scan := c.Scan
			if c.Doc != nil {
				scan = c.Doc.Scan
			}
			for _, hr := range headingReqs {
				found := false
				for _, h := range scan.Headings {
					if (hr.level == 0 || h.Level == hr.level) && strings.EqualFold(strings.TrimSpace(h.Text), hr.text) {
						found = true
						break
					}
				}
				if !found {
					diags = append(diags, Diagnostic{
						Code:     CodePolicyMissingHeading,
						Severity: missingHeadingSev,
						Path:     c.Path,
						Message:  fmt.Sprintf("missing required heading %q", hr.raw),
					})
				}
			}

			// --check-orphans uses document-level inbound edges (so links from index.md count!).
			if orphanLvl.Enabled() && len(b.DocInbound[c.Path]) == 0 {
				diags = append(diags, Diagnostic{
					Code:     CodePolicyOrphan,
					Severity: orphanSev,
					Path:     c.Path,
					Message:  "orphan concept (no bundle document links to it)",
				})
			}
		}
	}

	// 7. --check-index-coverage: every concept in directory D must be linked from D/index.md when present.
	// Skipped when body scanning was skipped because index links come from Markdown bodies.
	if !b.skipBodyScan {
		if idxLvl := rules[CodePolicyUnindexedConcept]; idxLvl.Enabled() {
			sev := idxLvl.Severity(SeverityWarning)
			for _, doc := range b.Docs {
				if doc.Kind != DocIndex {
					continue
				}
				idxDir := path.Dir(doc.Path)
				if idxDir == "." {
					idxDir = ""
				}
				linked := make(map[string]bool)
				for _, e := range b.DocOutbound[doc.Path] {
					linked[e.To] = true
				}
				for _, c := range b.Concepts {
					cDir := path.Dir(c.Path)
					if cDir == "." {
						cDir = ""
					}
					if cDir == idxDir && !linked[c.Path] {
						diags = append(diags, Diagnostic{
							Code:     CodePolicyUnindexedConcept,
							Severity: sev,
							Path:     doc.Path,
							Message:  fmt.Sprintf("index does not link concept %s", c.Path),
						})
					}
				}
			}
		}
	}

	// 8. Apply per-rule tri-state and severity overrides across all diagnostics
	// (including FailOnUnresolved escalations and any caller/bundle rules: overrides).
	diags = applyRuleOverrides(diags, rules)
	SortDiagnostics(diags)
	return diags
}

func readOSFileBounded(absPath string, maxBytes int64) ([]byte, bool, error) {
	f, err := os.Open(absPath)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	return readBounded(f, maxBytes)
}

// CheckExternalLinks validates relative links and #fragments inside host-supplied
// Markdown files located outside (or beside) the bundle (for example a repository's
// AGENTS.md), verifying exact filename case via os.ReadDir so macOS APFS and Linux
// behave identically. Cancellation returns ctx.Err(); per-file read and link issues
// are returned as sorted Diagnostics.
func CheckExternalLinks(ctx context.Context, b *Bundle, files []string) ([]Diagnostic, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if b == nil || len(files) == 0 {
		return nil, nil
	}

	absRoot, err := filepath.Abs(b.RootDir)
	if err != nil {
		absRoot = b.RootDir
	}
	if evalRoot, err := filepath.EvalSymlinks(absRoot); err == nil {
		absRoot = evalRoot
	}

	var diags []Diagnostic
	extScanCache := make(map[string]mdscan.Result)

	for _, fileArg := range files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		absFile, err := filepath.Abs(fileArg)
		if err != nil {
			diags = append(diags, Diagnostic{
				Code:     CodePolicyExternalBrokenLink,
				Severity: SeverityError,
				Path:     filepath.ToSlash(fileArg),
				Message:  fmt.Sprintf("cannot resolve external markdown file: %v", err),
			})
			continue
		}
		raw, tooLarge, err := readOSFileBounded(absFile, DefaultMaxFileBytes)
		if tooLarge {
			diags = append(diags, Diagnostic{
				Code:     CodeFileTooLarge,
				Severity: SeverityError,
				Path:     filepath.ToSlash(fileArg),
				Line:     1,
				Message:  fmt.Sprintf("external markdown file exceeds maximum size limit of %d bytes", DefaultMaxFileBytes),
			})
			continue
		}
		if err != nil {
			diags = append(diags, Diagnostic{
				Code:     CodePolicyExternalBrokenLink,
				Severity: SeverityError,
				Path:     filepath.ToSlash(fileArg),
				Message:  fmt.Sprintf("cannot read external markdown file: %v", err),
			})
			continue
		}

		label := filepath.ToSlash(fileArg)
		docFM, _ := frontmatter.Parse(raw)
		bodyStart, bodyLine := 0, 1
		if docFM.HasFrontmatter {
			bodyStart, bodyLine = docFM.BodyStart, docFM.BodyStartLine
		}
		scan := mdscan.Scan(raw, bodyStart, bodyLine)
		fileDir := filepath.Dir(absFile)
		if evalDir, err := filepath.EvalSymlinks(fileDir); err == nil {
			fileDir = evalDir
		}

		for _, lnk := range scan.Links {
			target := strings.TrimSpace(lnk.Target)
			if target == "" {
				continue
			}
			loc := target
			frag := ""
			if h := strings.IndexByte(loc, '#'); h >= 0 {
				frag = loc[h+1:]
				loc = loc[:h]
			}
			if q := strings.IndexByte(loc, '?'); q >= 0 {
				loc = loc[:q]
			}
			if loc == "" {
				if frag != "" {
					decFrag := unescapeFragment(frag)
					if !scan.HasFragment(decFrag) {
						diags = append(diags, Diagnostic{
							Code:     CodePolicyExternalBrokenFragment,
							Severity: SeverityError,
							Path:     label,
							Line:     lnk.Line,
							Message:  fmt.Sprintf("broken anchor #%s", frag),
						})
					}
				}
				continue
			}
			if hasURIScheme(loc) || strings.HasPrefix(loc, "//") {
				continue
			}
			decoded, err := url.PathUnescape(loc)
			if err != nil {
				diags = append(diags, Diagnostic{
					Code:     CodePolicyExternalBrokenLink,
					Severity: SeverityError,
					Path:     label,
					Line:     lnk.Line,
					Message:  fmt.Sprintf("invalid URI encoding in link %q", lnk.Target),
				})
				continue
			}

			var targetPath string
			if strings.HasPrefix(decoded, "/") {
				cleaned, escaped := resolveLexical("", decoded, true)
				if escaped {
					diags = append(diags, Diagnostic{
						Code:     CodePolicyExternalBrokenLink,
						Severity: SeverityError,
						Path:     label,
						Line:     lnk.Line,
						Message:  fmt.Sprintf("broken link -> %s", lnk.Target),
					})
					continue
				}
				targetPath = filepath.Join(absRoot, filepath.FromSlash(cleaned))
			} else {
				targetPath = filepath.Join(fileDir, filepath.FromSlash(decoded))
			}
			targetPath = filepath.Clean(targetPath)

			// Check exact case-sensitive existence on disk relative to fileDir / absRoot.
			baseForCase := fileDir
			if strings.HasPrefix(decoded, "/") {
				baseForCase = absRoot
			}
			if !existsCaseSensitive(targetPath, baseForCase) {
				diags = append(diags, Diagnostic{
					Code:     CodePolicyExternalBrokenLink,
					Severity: SeverityError,
					Path:     label,
					Line:     lnk.Line,
					Message:  fmt.Sprintf("broken link -> %s", lnk.Target),
				})
				continue
			}

			if frag == "" {
				continue
			}
			decFrag := unescapeFragment(frag)

			// If target is inside the bundle, check its already-scanned document anchors.
			if rel, err := filepath.Rel(absRoot, targetPath); err == nil && !strings.HasPrefix(rel, "..") && rel != ".." {
				relSlash := filepath.ToSlash(rel)
				if canon, isSym := b.SymlinkToCanonical[relSlash]; isSym {
					relSlash = canon
				}
				if bDoc, ok := b.DocByPath[relSlash]; ok {
					if !bDoc.Scan.HasFragment(decFrag) {
						diags = append(diags, Diagnostic{
							Code:     CodePolicyExternalBrokenFragment,
							Severity: SeverityError,
							Path:     label,
							Line:     lnk.Line,
							Message:  fmt.Sprintf("broken anchor -> %s", lnk.Target),
						})
					}
					continue
				}
			}

			// External .md target outside the bundle: scan and cache its anchors.
			if strings.HasSuffix(strings.ToLower(targetPath), ".md") {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				targetScan, cached := extScanCache[targetPath]
				if !cached {
					tRaw, tTooLarge, err := readOSFileBounded(targetPath, DefaultMaxFileBytes)
					if tTooLarge {
						diags = append(diags, Diagnostic{
							Code:     CodeFileTooLarge,
							Severity: SeverityError,
							Path:     label,
							Line:     lnk.Line,
							Message:  fmt.Sprintf("link target %s exceeds maximum size limit of %d bytes", lnk.Target, DefaultMaxFileBytes),
						})
						continue
					}
					if err != nil {
						diags = append(diags, Diagnostic{
							Code:     CodePolicyExternalBrokenLink,
							Severity: SeverityError,
							Path:     label,
							Line:     lnk.Line,
							Message:  fmt.Sprintf("cannot read link target %s: %v", lnk.Target, err),
						})
						continue
					}
					tfm, _ := frontmatter.Parse(tRaw)
					bs, bl := 0, 1
					if tfm.HasFrontmatter {
						bs, bl = tfm.BodyStart, tfm.BodyStartLine
					}
					targetScan = mdscan.Scan(tRaw, bs, bl)
					extScanCache[targetPath] = targetScan
				}
				if !targetScan.HasFragment(decFrag) {
					diags = append(diags, Diagnostic{
						Code:     CodePolicyExternalBrokenFragment,
						Severity: SeverityError,
						Path:     label,
						Line:     lnk.Line,
						Message:  fmt.Sprintf("broken anchor -> %s", lnk.Target),
					})
				}
			}
		}
	}
	SortDiagnostics(diags)
	return diags, nil
}

func unescapeFragment(frag string) string {
	if dec, err := url.PathUnescape(frag); err == nil {
		return dec
	}
	return frag
}

// existsCaseSensitive checks that targetPath exists with every path segment below
// the common ancestor of (targetPath, base) matching exact directory entry case.
func existsCaseSensitive(targetPath, base string) bool {
	if _, err := os.Stat(targetPath); err != nil {
		return false
	}
	common := commonAncestorDir(targetPath, base)
	rel, err := filepath.Rel(common, targetPath)
	if err != nil || rel == "." {
		return true
	}
	cur := common
	for _, part := range strings.Split(filepath.ToSlash(rel), "/") {
		if part == "" || part == "." {
			continue
		}
		entries, err := os.ReadDir(cur)
		if err != nil {
			return false
		}
		found := false
		for _, e := range entries {
			if e.Name() == part {
				found = true
				break
			}
		}
		if !found {
			return false
		}
		cur = filepath.Join(cur, part)
	}
	return true
}

func commonAncestorDir(a, b string) string {
	aParts := strings.Split(filepath.ToSlash(filepath.Clean(a)), "/")
	bParts := strings.Split(filepath.ToSlash(filepath.Clean(b)), "/")
	n := len(aParts)
	if len(bParts) < n {
		n = len(bParts)
	}
	i := 0
	for i < n && aParts[i] == bParts[i] {
		i++
	}
	if i == 0 {
		return string(filepath.Separator)
	}
	joined := strings.Join(aParts[:i], "/")
	if joined == "" {
		return "/"
	}
	return filepath.FromSlash(joined)
}
