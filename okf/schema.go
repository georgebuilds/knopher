package okf

import (
	"fmt"
	"strings"
	"time"

	"github.com/georgebuilds/knopher/frontmatter"
)

type rootFieldSpec struct {
	name   string
	decode func(meta *BundleMeta, e *frontmatter.MapEntry, versionLine *int, diags *[]Diagnostic)
}

type conceptFieldGroup struct {
	name   string
	keys   []string
	decode func(d *conceptDecoder)
}

// rootIndexSchema is the single declarative registry of OKF root index.md
// frontmatter fields. Both parseBundleMeta and knownRootIndexKeys derive from it.
var rootIndexSchema = []rootFieldSpec{
	{
		name: "okf_version",
		decode: func(meta *BundleMeta, e *frontmatter.MapEntry, versionLine *int, diags *[]Diagnostic) {
			*versionLine = e.KeyLine
			if v, ok := e.Value.AsString(); ok {
				trimmed := strings.TrimSpace(v)
				if trimmed == "" {
					*diags = append(*diags, Diagnostic{
						Code:     CodeUnsupportedVersion,
						Severity: SeverityWarning,
						Path:     "index.md",
						Line:     e.KeyLine,
						Message:  "okf_version is blank (expected semantic version such as \"0.3\")",
					})
					return
				}
				meta.OKFVersion = trimmed
				return
			}
			if txt, ok := e.Value.ScalarText(); ok {
				meta.OKFVersion = strings.TrimSpace(txt)
			}
			*diags = append(*diags, Diagnostic{
				Code:     CodeNonStringField,
				Severity: SeverityWarning,
				Path:     "index.md",
				Line:     e.KeyLine,
				Message:  fmt.Sprintf("okf_version reads as %s, not a string; quote it (e.g. okf_version: \"0.3\")", e.Value.TypeName()),
			})
		},
	},
	{
		name: "title",
		decode: func(meta *BundleMeta, e *frontmatter.MapEntry, _ *int, _ *[]Diagnostic) {
			if v, ok := e.Value.AsString(); ok {
				meta.Title = strings.TrimSpace(v)
			}
		},
	},
	{
		name: "description",
		decode: func(meta *BundleMeta, e *frontmatter.MapEntry, _ *int, _ *[]Diagnostic) {
			if v, ok := e.Value.AsString(); ok {
				meta.Description = strings.TrimSpace(v)
			}
		},
	},
	{
		name: "license",
		decode: func(meta *BundleMeta, e *frontmatter.MapEntry, _ *int, _ *[]Diagnostic) {
			if v, ok := e.Value.AsString(); ok {
				meta.License = strings.TrimSpace(v)
			}
		},
	},
}

// conceptSchemaGroups is the single declarative registry of OKF v0.3 concept
// frontmatter field groups. Both extractConceptFields and knownConceptKeys
// derive from this registry so decoding and unknown-key validation cannot drift.
var conceptSchemaGroups = []conceptFieldGroup{
	{
		name:   "identity",
		keys:   []string{"type", "title", "description", "tags"},
		decode: (*conceptDecoder).decodeIdentity,
	},
	{
		name:   "resource",
		keys:   []string{"resource"},
		decode: (*conceptDecoder).decodeResource,
	},
	{
		name:   "lifecycle",
		keys:   []string{"status", "superseded_by", "stale_after"},
		decode: (*conceptDecoder).decodeLifecycle,
	},
	{
		name:   "provenance",
		keys:   []string{"generated", "verified"},
		decode: (*conceptDecoder).decodeProvenance,
	},
	{
		name:   "sources",
		keys:   []string{"usage_window", "sources"},
		decode: (*conceptDecoder).decodeSources,
	},
	{
		name:   "computation",
		keys:   []string{"runtime", "parameters", "computation", "executor", "attester"},
		decode: (*conceptDecoder).decodeComputation,
	},
}

var (
	knownConceptKeys   = buildKnownConceptKeys()
	knownRootIndexKeys = buildKnownRootIndexKeys()
)

func buildKnownConceptKeys() map[string]bool {
	m := make(map[string]bool)
	for _, g := range conceptSchemaGroups {
		for _, k := range g.keys {
			m[k] = true
		}
	}
	return m
}

func buildKnownRootIndexKeys() map[string]bool {
	m := make(map[string]bool, len(rootIndexSchema))
	for _, f := range rootIndexSchema {
		m[f.name] = true
	}
	return m
}

func parseBundleMeta(root *frontmatter.Node) (BundleMeta, SpecVersion, []Diagnostic) {
	var meta BundleMeta
	var diags []Diagnostic
	versionLine := 1

	for _, f := range rootIndexSchema {
		if e, ok := root.Lookup(f.name); ok && !e.Value.IsEmpty() {
			f.decode(&meta, e, &versionLine, &diags)
		}
	}

	specVer := ParseSpecVersion(meta.OKFVersion)
	if !specVer.Supported {
		msg := fmt.Sprintf("unrecognized okf_version %q (expected semantic version such as \"0.3\"; continuing with 0.3 rules)", meta.OKFVersion)
		if specVer.Parsed {
			msg = fmt.Sprintf("unsupported okf_version %q (knopher supports 0.1, 0.2, and 0.3; continuing with 0.3 rules)", meta.OKFVersion)
		}
		diags = append(diags, Diagnostic{
			Code:     CodeUnsupportedVersion,
			Severity: SeverityWarning,
			Path:     "index.md",
			Line:     versionLine,
			Message:  msg,
		})
	}
	return meta, specVer, diags
}

type conceptDecoder struct {
	concept *Concept
	root    *frontmatter.Node
	specVer SpecVersion
	asOf    time.Time
	diags   *[]Diagnostic
}

func extractConceptFields(c *Concept, root *frontmatter.Node, specVer SpecVersion, asOf time.Time, diags *[]Diagnostic) {
	d := &conceptDecoder{
		concept: c,
		root:    root,
		specVer: specVer,
		asOf:    asOf,
		diags:   diags,
	}
	for _, group := range conceptSchemaGroups {
		group.decode(d)
	}
}

func (d *conceptDecoder) warn(code string, line int, msg string) {
	*d.diags = append(*d.diags, Diagnostic{
		Code:     code,
		Severity: SeverityWarning,
		Path:     d.concept.Path,
		Line:     line,
		Message:  msg,
	})
}

func (d *conceptDecoder) decodeStringField(key string, dst *string) {
	e, ok := d.root.Lookup(key)
	if !ok || e.Value.IsEmpty() {
		return
	}
	if v, ok := e.Value.AsString(); ok {
		*dst = strings.TrimSpace(v)
		return
	}
	d.warn(CodeNonStringField, e.KeyLine, fmt.Sprintf("%s reads as %s, not a string; quote it", key, e.Value.TypeName()))
}

func (d *conceptDecoder) decodePathRef(e *frontmatter.MapEntry, fieldLabel, edgeKind string, dst *string) {
	if v, ok := e.Value.AsString(); ok && strings.TrimSpace(v) != "" {
		val := strings.TrimSpace(v)
		*dst = val
		d.concept.pathRefs = append(d.concept.pathRefs, pathFieldRef{kind: edgeKind, raw: val, line: e.KeyLine})
		return
	}
	d.warn(CodeNonStringField, e.KeyLine, fmt.Sprintf("%s holds a path or URI; it reads as %s", fieldLabel, e.Value.TypeName()))
}

// decodeIdentity decodes title, description, and tags (type is already decoded during classification).
func (d *conceptDecoder) decodeIdentity() {
	d.decodeStringField("title", &d.concept.Title)
	d.decodeStringField("description", &d.concept.Description)
	d.decodeTags()
}

// decodeTags implements OKF §4.1 & §11.2 rule 2: accept a single string scalar as
// a 1-item list without comma-splitting, emitting okf/scalar-tags.
func (d *conceptDecoder) decodeTags() {
	e, ok := d.root.Lookup("tags")
	if !ok || e.Value.IsEmpty() {
		return
	}
	switch e.Value.Kind {
	case frontmatter.KindScalar:
		if v, ok := e.Value.AsString(); ok && strings.TrimSpace(v) != "" {
			d.concept.Tags = append(d.concept.Tags, strings.TrimSpace(v))
			d.warn(CodeScalarTags, e.KeyLine, "write tags as a YAML list; a scalar reads as one tag")
		} else {
			d.warn(CodeNonStringField, e.KeyLine, fmt.Sprintf("tags must be a list of strings, found %s", e.Value.TypeName()))
		}
	case frontmatter.KindSequence:
		nonStringWarned := false
		for _, item := range e.Value.Items {
			if item.IsEmpty() {
				continue
			}
			if v, ok := item.AsString(); ok && strings.TrimSpace(v) != "" {
				d.concept.Tags = append(d.concept.Tags, strings.TrimSpace(v))
			} else if txt, ok := item.ScalarText(); ok && strings.TrimSpace(txt) != "" {
				d.concept.Tags = append(d.concept.Tags, strings.TrimSpace(txt))
				if !nonStringWarned {
					nonStringWarned = true
					d.warn(CodeNonStringField, item.Line, fmt.Sprintf("tag reads as %s, not a string; quote it", item.TypeName()))
				}
			} else if !nonStringWarned {
				nonStringWarned = true
				d.warn(CodeNonStringField, item.Line, fmt.Sprintf("tag must be a string, found %s", item.TypeName()))
			}
		}
	default:
		d.warn(CodeNonStringField, e.KeyLine, fmt.Sprintf("tags must be a YAML list of strings, found %s", e.Value.TypeName()))
	}
}

func (d *conceptDecoder) decodeResource() {
	if e, ok := d.root.Lookup("resource"); ok && !e.Value.IsEmpty() {
		d.decodePathRef(e, "resource", EdgeResource, &d.concept.Resource)
	}
}

// decodeLifecycle decodes status (§5.4), superseded_by (§5.4), and stale_after (§5.5 & §11.2).
func (d *conceptDecoder) decodeLifecycle() {
	d.decodeStatus()
	d.decodeSupersededBy()
	d.decodeStaleAfter()
}

func (d *conceptDecoder) decodeStatus() {
	e, ok := d.root.Lookup("status")
	if !ok || e.Value.IsEmpty() {
		return
	}
	if v, ok := e.Value.AsString(); ok {
		s := strings.TrimSpace(v)
		if s == "" {
			return
		}
		d.concept.Status = s
		switch s {
		case "draft", "stable", "deprecated":
			d.concept.StatusKnown = true
		default:
			d.concept.StatusKnown = false
			d.warn(CodeUnknownStatus, e.KeyLine, fmt.Sprintf("unknown status value %q (expected draft, stable, or deprecated)", s))
		}
		return
	}
	if txt, ok := e.Value.ScalarText(); ok {
		d.concept.Status = txt
	}
	d.concept.StatusKnown = false
	d.warn(CodeNonStringField, e.KeyLine, fmt.Sprintf("status reads as %s, not a string; quote it", e.Value.TypeName()))
}

func (d *conceptDecoder) decodeSupersededBy() {
	e, ok := d.root.Lookup("superseded_by")
	if !ok || e.Value.IsEmpty() {
		return
	}
	v, ok := e.Value.AsString()
	if !ok || strings.TrimSpace(v) == "" {
		d.warn(CodeNonStringField, e.KeyLine, fmt.Sprintf("superseded_by holds a path or URI; it reads as %s", e.Value.TypeName()))
		return
	}
	d.concept.SupersededByRaw = strings.TrimSpace(v)
	d.concept.SupersededByLine = e.KeyLine
	if d.concept.Status != "deprecated" {
		d.warn(CodeSupersededNotDeprecated, e.KeyLine, fmt.Sprintf("superseded_by is set but status is %q (only meaningful with status: deprecated)", d.concept.Status))
	}
	d.concept.pathRefs = append(d.concept.pathRefs, pathFieldRef{kind: EdgeSupersededBy, raw: d.concept.SupersededByRaw, line: e.KeyLine})
}

func (d *conceptDecoder) decodeStaleAfter() {
	e, ok := d.root.Lookup("stale_after")
	if !ok || e.Value.IsEmpty() {
		return
	}
	v, ok := e.Value.AsString()
	if !ok {
		d.concept.Stale = true
		d.concept.StaleMalformed = true
		if txt, hasTxt := e.Value.ScalarText(); hasTxt {
			d.concept.StaleAfterRaw = txt
		}
		d.warn(CodeInvalidTimestamp, e.KeyLine, fmt.Sprintf("malformed stale_after (%s): treated as stale", e.Value.TypeName()))
		return
	}
	d.concept.StaleAfterRaw = strings.TrimSpace(v)
	ts, _, err := ParseTimestamp(d.concept.StaleAfterRaw)
	if err != nil {
		d.concept.Stale = true
		d.concept.StaleMalformed = true
		d.warn(CodeInvalidTimestamp, e.KeyLine, fmt.Sprintf("malformed stale_after timestamp %q: treated as stale", d.concept.StaleAfterRaw))
		return
	}
	d.concept.StaleAfter = &ts
	if !d.asOf.Before(ts) {
		// Mark stale unconditionally for search/show/list/stats;
		// okf/stale-concept diagnostic is gated by Policy.CheckStale so CI doesn't time-bomb.
		d.concept.Stale = true
	}
}

// decodeProvenance decodes generated (§5.2), verified (§5.2–§5.3), legacy v0.1
// timestamp fallback, and computes trust tier.
func (d *conceptDecoder) decodeProvenance() {
	d.decodeGenerated()
	d.decodeVerified()
	d.concept.TrustTier = computeTrustTier(d.concept.Generated, d.concept.Verified)
	d.concept.VerifiedBeforeChange = len(d.concept.Verified) > 0 && d.concept.TrustTier == TrustUnverified
}

func (d *conceptDecoder) decodeGenerated() {
	e, ok := d.root.Lookup("generated")
	if !ok || e.Value.IsEmpty() {
		if d.specVer.AllowsLegacyTimestamps() {
			if te, hasTS := d.root.Lookup("timestamp"); hasTS && !te.Value.IsEmpty() {
				if tsStr, ok := te.Value.AsString(); ok {
					if ts, _, err := ParseTimestamp(tsStr); err == nil {
						d.concept.Generated = &ActorEvent{At: ts, HasAt: true, Line: te.KeyLine}
					}
				}
			}
		}
		return
	}
	if e.Value.Kind != frontmatter.KindMapping {
		d.warn(CodeMissingRequiredField, e.KeyLine, "generated must be a mapping with required 'by' key")
		return
	}
	byNode := e.Value.Get("by")
	byVal, hasBy := byNode.AsString()
	byVal = strings.TrimSpace(byVal)
	if !hasBy || byVal == "" {
		d.warn(CodeMissingRequiredField, e.KeyLine, "generated is missing required 'by' key")
		return
	}
	if !isValidActor(byVal) {
		d.warn(CodeInvalidActor, byNode.Line, fmt.Sprintf("generated.by %q is not a valid OKF actor (<producer>/<version> or <scheme>:<id>)", byVal))
	}
	ev := &ActorEvent{By: byVal, Line: e.KeyLine}
	if atEntry, hasAtKey := e.Value.Lookup("at"); hasAtKey && !atEntry.Value.IsEmpty() {
		if atStr, ok := atEntry.Value.AsString(); ok && strings.TrimSpace(atStr) != "" {
			ts, dateOnly, err := ParseTimestamp(atStr)
			if err != nil {
				d.warn(CodeInvalidTimestamp, atEntry.KeyLine, fmt.Sprintf("invalid generated.at timestamp %q", atStr))
			} else {
				ev.At = ts
				ev.HasAt = true
				if dateOnly {
					d.warn(CodeGeneratedDateOnly, atEntry.KeyLine, "generated.at should use full RFC 3339 date-time rather than date-only (compared against verified[].at)")
				}
			}
		} else {
			d.warn(CodeInvalidTimestamp, atEntry.KeyLine, fmt.Sprintf("invalid generated.at (%s)", atEntry.Value.TypeName()))
		}
	}
	d.concept.Generated = ev
}

func (d *conceptDecoder) decodeVerified() {
	e, ok := d.root.Lookup("verified")
	if !ok || e.Value.IsEmpty() {
		return
	}
	for _, item := range e.Value.AsItems() {
		if item.Kind != frontmatter.KindMapping {
			d.warn(CodeMissingRequiredField, item.Line, "verified entry must be a mapping with 'by' and 'at'")
			continue
		}
		byNode := item.Get("by")
		byStr, hasBy := byNode.AsString()
		byStr = strings.TrimSpace(byStr)
		atEntry, hasAtKey := item.Lookup("at")
		if !hasBy || byStr == "" || !hasAtKey || atEntry.Value.IsEmpty() {
			d.warn(CodeMissingRequiredField, item.Line, "verified entry is missing required 'by' or 'at' key")
			continue
		}
		if !isValidActor(byStr) {
			d.warn(CodeInvalidActor, byNode.Line, fmt.Sprintf("verified.by %q is not a valid OKF actor (<producer>/<version> or <scheme>:<id>)", byStr))
		}
		atStr, ok := atEntry.Value.AsString()
		if !ok {
			d.warn(CodeInvalidTimestamp, atEntry.KeyLine, "verified.at must be a timestamp string")
			continue
		}
		ts, _, err := ParseTimestamp(atStr)
		if err != nil {
			d.warn(CodeInvalidTimestamp, atEntry.KeyLine, fmt.Sprintf("invalid verified.at timestamp %q", atStr))
			continue
		}
		d.concept.Verified = append(d.concept.Verified, ActorEvent{
			By:    byStr,
			At:    ts,
			HasAt: true,
			Line:  item.Line,
		})
	}
}

// decodeSources decodes usage_window and sources (§5.1 & §7).
func (d *conceptDecoder) decodeSources() {
	if e, ok := d.root.Lookup("usage_window"); ok && !e.Value.IsEmpty() {
		validateUsageWindow(d.concept.Path, e.Value, d.diags)
	}
	e, ok := d.root.Lookup("sources")
	if !ok || e.Value.IsEmpty() {
		return
	}
	for _, item := range e.Value.AsItems() {
		if item.Kind != frontmatter.KindMapping {
			d.warn(CodeMissingRequiredField, item.Line, "sources entry must be a mapping with required 'resource' key")
			continue
		}
		resEntry, hasRes := item.Lookup("resource")
		if !hasRes || resEntry.Value.IsEmpty() {
			d.warn(CodeMissingRequiredField, item.Line, "sources entry is missing required 'resource' key")
			continue
		}
		resStr, ok := resEntry.Value.AsString()
		resStr = strings.TrimSpace(resStr)
		if !ok || resStr == "" {
			d.warn(CodeNonStringField, resEntry.KeyLine, fmt.Sprintf("sources[].resource holds a path, URI, or scope descriptor; it reads as %s", resEntry.Value.TypeName()))
			continue
		}

		src := Source{
			Resource: resStr,
			Line:     item.Line,
		}
		if v, ok := item.Get("id").AsString(); ok {
			src.ID = strings.TrimSpace(v)
		}
		if v, ok := item.Get("title").AsString(); ok {
			src.Title = strings.TrimSpace(v)
		}
		if authEntry, hasAuth := item.Lookup("author"); hasAuth && !authEntry.Value.IsEmpty() {
			if v, ok := authEntry.Value.AsString(); ok {
				src.Author = strings.TrimSpace(v)
				if src.Author != "" && !isValidActor(src.Author) {
					d.warn(CodeInvalidActor, authEntry.KeyLine, fmt.Sprintf("sources[].author %q is not a valid OKF actor", src.Author))
				}
			} else {
				d.warn(CodeInvalidActor, authEntry.KeyLine, fmt.Sprintf("sources[].author reads as %s, expected actor string", authEntry.Value.TypeName()))
			}
		}
		if ucNode := item.Get("usage_count"); ucNode != nil && ucNode.ScalarKind == frontmatter.ScalarInt {
			src.UsageCount = ucNode.IntVal
			src.HasUsageCount = true
		}
		if lmEntry, hasLM := item.Lookup("last_modified"); hasLM && !lmEntry.Value.IsEmpty() {
			if lmStr, ok := lmEntry.Value.AsString(); ok && strings.TrimSpace(lmStr) != "" {
				ts, _, err := ParseTimestamp(lmStr)
				if err != nil {
					d.warn(CodeInvalidTimestamp, lmEntry.KeyLine, fmt.Sprintf("invalid sources[].last_modified timestamp %q", lmStr))
				} else {
					src.LastModified = &ts
				}
			} else {
				d.warn(CodeInvalidTimestamp, lmEntry.KeyLine, fmt.Sprintf("invalid sources[].last_modified (%s)", lmEntry.Value.TypeName()))
			}
		}
		if uw := item.Get("usage_window"); uw != nil && !uw.IsEmpty() {
			validateUsageWindow(d.concept.Path, uw, d.diags)
		}

		d.concept.Sources = append(d.concept.Sources, src)
		d.concept.pathRefs = append(d.concept.pathRefs, pathFieldRef{
			kind:  EdgeSourcesResource,
			raw:   resStr,
			line:  resEntry.KeyLine,
			scope: true,
		})
	}
}

// decodeComputation decodes Attested Computation fields (§10.2).
func (d *conceptDecoder) decodeComputation() {
	if v, ok := d.root.Get("runtime").AsString(); ok {
		d.concept.Runtime = strings.TrimSpace(v)
	}
	if d.concept.Type == "Attested Computation" && d.concept.Runtime == "" {
		d.warn(CodeMissingRuntime, 1, "Attested Computation requires a 'runtime' field")
	}
	if e, ok := d.root.Lookup("computation"); ok && !e.Value.IsEmpty() {
		d.decodePathRef(e, "computation", EdgeComputation, &d.concept.ComputationRaw)
	}
	d.decodeParameters()
	d.decodeExecutor()
	d.decodeAttester()
}

func (d *conceptDecoder) decodeParameters() {
	e, ok := d.root.Lookup("parameters")
	if !ok || e.Value.IsEmpty() {
		return
	}
	for _, item := range e.Value.AsItems() {
		if item.Kind != frontmatter.KindMapping {
			d.warn(CodeMissingRequiredField, item.Line, "parameters entry must be a mapping with 'name' and 'type'")
			continue
		}
		nameStr, hasName := item.Get("name").AsString()
		typeStr, hasType := item.Get("type").AsString()
		if !hasName || strings.TrimSpace(nameStr) == "" || !hasType || strings.TrimSpace(typeStr) == "" {
			d.warn(CodeMissingRequiredField, item.Line, "parameters entry is missing required 'name' or 'type'")
			continue
		}
		req := false
		if reqNode := item.Get("required"); reqNode != nil && reqNode.ScalarKind == frontmatter.ScalarBool {
			req = reqNode.BoolVal
		}
		d.concept.Parameters = append(d.concept.Parameters, Parameter{
			Name:     strings.TrimSpace(nameStr),
			Type:     strings.TrimSpace(typeStr),
			Required: req,
			Line:     item.Line,
		})
	}
}

func (d *conceptDecoder) decodeExecutor() {
	e, ok := d.root.Lookup("executor")
	if !ok || e.Value.IsEmpty() {
		return
	}
	if e.Value.Kind != frontmatter.KindMapping {
		d.warn(CodeNonStringField, e.KeyLine, fmt.Sprintf("executor must be a mapping, found %s", e.Value.TypeName()))
		return
	}
	if re, hasRes := e.Value.Lookup("resource"); hasRes && !re.Value.IsEmpty() {
		d.decodePathRef(re, "executor.resource", EdgeExecutorResource, &d.concept.ExecutorResource)
	}
	if rec := e.Value.Get("receipt"); rec != nil && !rec.IsEmpty() {
		for _, item := range rec.AsItems() {
			if v, ok := item.AsString(); ok && strings.TrimSpace(v) != "" {
				d.concept.ExecutorReceipt = append(d.concept.ExecutorReceipt, strings.TrimSpace(v))
			}
		}
	}
}

func (d *conceptDecoder) decodeAttester() {
	e, ok := d.root.Lookup("attester")
	if !ok || e.Value.IsEmpty() {
		return
	}
	if e.Value.Kind != frontmatter.KindMapping {
		d.warn(CodeNonStringField, e.KeyLine, fmt.Sprintf("attester must be a mapping, found %s", e.Value.TypeName()))
		return
	}
	if re, hasRes := e.Value.Lookup("resource"); hasRes && !re.Value.IsEmpty() {
		d.decodePathRef(re, "attester.resource", EdgeAttesterResource, &d.concept.AttesterResource)
	}
}
