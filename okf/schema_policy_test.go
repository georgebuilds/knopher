package okf

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/georgebuilds/knopher/frontmatter"
)

func TestSpecVersionParsingAndCapabilities(t *testing.T) {
	tests := []struct {
		raw            string
		declared       bool
		parsed         bool
		known          bool
		supported      bool
		major, minor   int
		patch          int
		hasPatch       bool
		mode           VersionMode
		reqType        bool
		bareRootPath   bool
		legacyTS       bool
		wantStringForm string
	}{
		{
			raw: "", declared: false, parsed: false, known: false, supported: true,
			mode: VersionUnversioned, reqType: false, bareRootPath: true, legacyTS: true, wantStringForm: "unversioned",
		},
		{
			raw: "   ", declared: false, parsed: false, known: false, supported: true,
			mode: VersionUnversioned, reqType: false, bareRootPath: true, legacyTS: true, wantStringForm: "unversioned",
		},
		{
			raw: "0.1", declared: true, parsed: true, known: true, supported: true,
			major: 0, minor: 1, mode: VersionLegacy, reqType: true, bareRootPath: true, legacyTS: true, wantStringForm: "0.1",
		},
		{
			raw: "0.1.4", declared: true, parsed: true, known: true, supported: true,
			major: 0, minor: 1, patch: 4, hasPatch: true, mode: VersionLegacy, reqType: true, bareRootPath: true, legacyTS: true, wantStringForm: "0.1.4",
		},
		{
			raw: "0.2", declared: true, parsed: true, known: true, supported: true,
			major: 0, minor: 2, mode: VersionLegacy, reqType: true, bareRootPath: true, legacyTS: true, wantStringForm: "0.2",
		},
		{
			raw: "0.3", declared: true, parsed: true, known: true, supported: true,
			major: 0, minor: 3, mode: Version03, reqType: false, bareRootPath: false, legacyTS: false, wantStringForm: "0.3",
		},
		{
			raw: "0.3.1", declared: true, parsed: true, known: true, supported: true,
			major: 0, minor: 3, patch: 1, hasPatch: true, mode: Version03, reqType: false, bareRootPath: false, legacyTS: false, wantStringForm: "0.3.1",
		},
		{
			raw: "0.4", declared: true, parsed: true, known: false, supported: false,
			major: 0, minor: 4, mode: Version03, reqType: false, bareRootPath: false, legacyTS: false, wantStringForm: "0.4",
		},
		{
			raw: "1.0", declared: true, parsed: true, known: false, supported: false,
			major: 1, minor: 0, mode: Version03, reqType: false, bareRootPath: false, legacyTS: false, wantStringForm: "1.0",
		},
		{
			raw: "0.0", declared: true, parsed: true, known: false, supported: false,
			major: 0, minor: 0, mode: Version03, reqType: false, bareRootPath: false, legacyTS: false, wantStringForm: "0.0",
		},
		{
			raw: "0.3.x", declared: true, parsed: false, known: false, supported: false,
			mode: Version03, reqType: false, bareRootPath: false, legacyTS: false, wantStringForm: "0.3.x",
		},
		{
			raw: "foo", declared: true, parsed: false, known: false, supported: false,
			mode: Version03, reqType: false, bareRootPath: false, legacyTS: false, wantStringForm: "foo",
		},
		{
			raw: "v0.3", declared: true, parsed: false, known: false, supported: false,
			mode: Version03, reqType: false, bareRootPath: false, legacyTS: false, wantStringForm: "v0.3",
		},
		{
			raw: "01.3", declared: true, parsed: false, known: false, supported: false,
			mode: Version03, reqType: false, bareRootPath: false, legacyTS: false, wantStringForm: "01.3",
		},
		{
			raw: "0.3.1.2", declared: true, parsed: false, known: false, supported: false,
			mode: Version03, reqType: false, bareRootPath: false, legacyTS: false, wantStringForm: "0.3.1.2",
		},
		{
			raw: "999999999999999.0", declared: true, parsed: false, known: false, supported: false,
			mode: Version03, reqType: false, bareRootPath: false, legacyTS: false, wantStringForm: "999999999999999.0",
		},
	}

	for _, tc := range tests {
		sv := ParseSpecVersion(tc.raw)
		if sv.Declared != tc.declared || sv.Parsed != tc.parsed || sv.Known != tc.known || sv.Supported != tc.supported {
			t.Errorf("ParseSpecVersion(%q) flags = %+v, want declared=%v parsed=%v known=%v supported=%v",
				tc.raw, sv, tc.declared, tc.parsed, tc.known, tc.supported)
		}
		if sv.Major != tc.major || sv.Minor != tc.minor || sv.Patch != tc.patch || sv.HasPatch != tc.hasPatch {
			t.Errorf("ParseSpecVersion(%q) nums = %d.%d.%d (hasPatch=%v), want %d.%d.%d (%v)",
				tc.raw, sv.Major, sv.Minor, sv.Patch, sv.HasPatch, tc.major, tc.minor, tc.patch, tc.hasPatch)
		}
		if sv.Mode() != tc.mode || sv.String() != tc.wantStringForm {
			t.Errorf("ParseSpecVersion(%q) mode/string = (%v, %q), want (%v, %q)",
				tc.raw, sv.Mode(), sv.String(), tc.mode, tc.wantStringForm)
		}
		if sv.RequiresConceptType() != tc.reqType ||
			sv.SkipsNonConcepts() != !tc.reqType ||
			sv.AllowsBareRootPathFallback() != tc.bareRootPath ||
			sv.AllowsLegacyTimestamps() != tc.legacyTS {
			t.Errorf("ParseSpecVersion(%q) capabilities mismatch: %+v", tc.raw, sv)
		}
	}

	// Verify SpecVersionFromMode and ParseOptions.SpecVersion precedence.
	if sv := SpecVersionFromMode(VersionUnversioned); sv.Mode() != VersionUnversioned || !sv.Supported {
		t.Errorf("SpecVersionFromMode(VersionUnversioned) = %+v", sv)
	}
	if sv := SpecVersionFromMode(VersionLegacy); sv.Mode() != VersionLegacy || !sv.RequiresConceptType() {
		t.Errorf("SpecVersionFromMode(VersionLegacy) = %+v", sv)
	}
	if sv := SpecVersionFromMode(Version03); sv.Mode() != Version03 || sv.RequiresConceptType() {
		t.Errorf("SpecVersionFromMode(Version03) = %+v", sv)
	}

	legacySV := ParseSpecVersion("0.2")
	_, diags := ParseDocumentBytes("plain.md", []byte("# Plain\n"), ParseOptions{
		VersionMode: Version03,
		SpecVersion: &legacySV,
	})
	if !hasDiag(diags, CodeMissingType, SeverityError, "plain.md") {
		t.Errorf("expected SpecVersion to take precedence over VersionMode, got %#v", diags)
	}
}

func TestUnknownOKFVersionDiagnostics(t *testing.T) {
	cases := []struct {
		name            string
		indexContent    string
		wantUnsupported bool
		wantNonString   bool
		wantSupported   bool
		wantMode        VersionMode
	}{
		{
			name:            "future 0.4",
			indexContent:    "---\nokf_version: \"0.4\"\ntitle: Future\n---\n",
			wantUnsupported: true,
			wantSupported:   false,
			wantMode:        Version03,
		},
		{
			name:            "future 1.0",
			indexContent:    "---\nokf_version: \"1.0\"\ntitle: Major\n---\n",
			wantUnsupported: true,
			wantSupported:   false,
			wantMode:        Version03,
		},
		{
			name:            "typo 0.3.x",
			indexContent:    "---\nokf_version: \"0.3.x\"\ntitle: Typo\n---\n",
			wantUnsupported: true,
			wantSupported:   false,
			wantMode:        Version03,
		},
		{
			name:            "garbage foo",
			indexContent:    "---\nokf_version: \"foo\"\ntitle: Garbage\n---\n",
			wantUnsupported: true,
			wantSupported:   false,
			wantMode:        Version03,
		},
		{
			name:            "blank whitespace",
			indexContent:    "---\nokf_version: \"   \"\ntitle: Blank\n---\n",
			wantUnsupported: true,
			wantSupported:   true, // trimmed raw is empty (unversioned), but blank literal emits warning
			wantMode:        VersionUnversioned,
		},
		{
			name:            "unquoted float 0.4 emits both non-string and unsupported",
			indexContent:    "---\nokf_version: 0.4\ntitle: FloatFuture\n---\n",
			wantUnsupported: true,
			wantNonString:   true,
			wantSupported:   false,
			wantMode:        Version03,
		},
		{
			name:            "unquoted float 0.3 emits only non-string",
			indexContent:    "---\nokf_version: 0.3\ntitle: Float03\n---\n",
			wantUnsupported: false,
			wantNonString:   true,
			wantSupported:   true,
			wantMode:        Version03,
		},
		{
			name:            "supported patch 0.3.1",
			indexContent:    "---\nokf_version: \"0.3.1\"\ntitle: Patch03\n---\n",
			wantUnsupported: false,
			wantSupported:   true,
			wantMode:        Version03,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, dir, "index.md", tc.indexContent)
			writeFile(t, dir, "README.md", "# Plain non-concept\n")
			writeFile(t, dir, "targets/new.md", "---\ntype: Metric\n---\n# New\n")
			writeFile(t, dir, "sub/old.md", "---\ntype: Metric\nstatus: deprecated\nsuperseded_by: targets/new.md\n---\n")

			b, err := Load(dir, LoadOptions{AsOf: time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)})
			if err != nil {
				t.Fatalf("Load failed: %v", err)
			}
			if b.SpecVersion.Supported != tc.wantSupported {
				t.Errorf("b.SpecVersion.Supported = %v, want %v (sv=%+v)", b.SpecVersion.Supported, tc.wantSupported, b.SpecVersion)
			}
			if b.VersionMode != tc.wantMode {
				t.Errorf("b.VersionMode = %v, want %v", b.VersionMode, tc.wantMode)
			}
			gotUnsupported := hasDiag(b.Diagnostics, CodeUnsupportedVersion, SeverityWarning, "index.md")
			if gotUnsupported != tc.wantUnsupported {
				t.Errorf("has okf/unsupported-version = %v, want %v; diags=%#v", gotUnsupported, tc.wantUnsupported, b.Diagnostics)
			}
			gotNonString := hasDiag(b.Diagnostics, CodeNonStringField, SeverityWarning, "index.md")
			if gotNonString != tc.wantNonString {
				t.Errorf("has okf/non-string-field = %v, want %v; diags=%#v", gotNonString, tc.wantNonString, b.Diagnostics)
			}
			if tc.wantMode == Version03 {
				if hasDiag(b.Diagnostics, CodeMissingType, SeverityError, "README.md") {
					t.Errorf("expected 0.3 best-effort mode to skip README.md")
				}
				if !hasDiag(b.Diagnostics, CodeDanglingSupersededBy, SeverityWarning, "sub/old.md") {
					t.Errorf("expected 0.3 best-effort mode to disable bare root path fallback")
				}
			}
		})
	}

	// ParseDocumentBytes on root index.md also surfaces okf/unsupported-version.
	_, idxDiags := ParseDocumentBytes("index.md", []byte("---\nokf_version: \"0.4\"\n---\n"), ParseOptions{})
	if !hasDiag(idxDiags, CodeUnsupportedVersion, SeverityWarning, "index.md") {
		t.Fatalf("expected ParseDocumentBytes(index.md) to emit okf/unsupported-version, got %#v", idxDiags)
	}
}

func TestSchemaRegistryParity(t *testing.T) {
	// 1. No duplicate keys in rootIndexSchema, and 1:1 parity with knownRootIndexKeys.
	seenRoot := make(map[string]bool)
	for _, f := range rootIndexSchema {
		if seenRoot[f.name] {
			t.Fatalf("duplicate key %q in rootIndexSchema", f.name)
		}
		seenRoot[f.name] = true
		if !knownRootIndexKeys[f.name] {
			t.Errorf("rootIndexSchema key %q missing from knownRootIndexKeys", f.name)
		}
	}
	if len(seenRoot) != len(knownRootIndexKeys) {
		t.Errorf("knownRootIndexKeys len=%d != rootIndexSchema len=%d", len(knownRootIndexKeys), len(seenRoot))
	}

	// 2. No duplicate keys in conceptSchemaGroups, and 1:1 parity with knownConceptKeys.
	seenConcept := make(map[string]bool)
	for _, g := range conceptSchemaGroups {
		if g.decode == nil {
			t.Errorf("conceptSchemaGroups %q has nil decoder", g.name)
		}
		for _, k := range g.keys {
			if seenConcept[k] {
				t.Fatalf("duplicate key %q in conceptSchemaGroups", k)
			}
			seenConcept[k] = true
			if !knownConceptKeys[k] {
				t.Errorf("conceptSchemaGroups key %q missing from knownConceptKeys", k)
			}
		}
	}
	if len(seenConcept) != len(knownConceptKeys) {
		t.Errorf("knownConceptKeys len=%d != conceptSchemaGroups total keys=%d", len(knownConceptKeys), len(seenConcept))
	}

	// 3. No duplicate keys in policySchema or allRuleCodes, and 1:1 parity with KnownRuleCodes.
	seenPolicy := make(map[string]bool)
	for _, p := range policySchema {
		if seenPolicy[p.name] {
			t.Fatalf("duplicate key %q in policySchema", p.name)
		}
		seenPolicy[p.name] = true
	}
	seenRules := make(map[string]bool)
	for _, c := range allRuleCodes {
		if seenRules[c] {
			t.Fatalf("duplicate rule code %q in allRuleCodes", c)
		}
		seenRules[c] = true
		if !IsKnownRuleCode(c) {
			t.Errorf("IsKnownRuleCode(%q) = false", c)
		}
	}
	if got := KnownRuleCodes(); len(got) != len(allRuleCodes) {
		t.Errorf("KnownRuleCodes() len=%d != allRuleCodes len=%d", len(got), len(allRuleCodes))
	}

	// 4. End-to-end verification: a concept with every registered concept key and
	// root index with every registered root key pass RequireExtensionPrefix cleanly.
	dir := t.TempDir()
	writeFile(t, dir, "index.md", `---
okf_version: "0.3"
title: Full Root
description: Desc
license: MIT
x-custom: ok
---
`)
	writeFile(t, dir, "full.md", `---
type: Attested Computation
title: Full Concept
description: All keys present
resource: https://example.com/resource
tags: [a]
status: stable
stale_after: "2027-01-01T00:00:00Z"
generated: { by: "agent/v1", at: "2026-06-01T00:00:00Z" }
verified: { by: "human:alice", at: "2026-06-02T00:00:00Z" }
usage_window: { from: "2026-05-01T00:00:00Z", to: "2026-06-01T00:00:00Z" }
sources:
  - resource: https://example.com/src
runtime: sql
parameters:
  - { name: p, type: string, required: true }
computation: /script.sql
executor:
  resource: https://example.com/exec
  receipt: [id]
attester:
  resource: https://example.com/att
x-note: allowed
---
# Full
`)
	writeFile(t, dir, "deprecated.md", `---
type: Note
status: deprecated
superseded_by: /full.md
---
`)
	writeFile(t, dir, "script.sql", "SELECT 1;\n")

	b, err := Load(dir, LoadOptions{
		AsOf:   time.Date(2026, 6, 15, 0, 0, 0, 0, time.UTC),
		Policy: Policy{RequireExtensionPrefix: true},
	})
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if len(b.Diagnostics) != 0 {
		t.Fatalf("expected 0 diagnostics when using only registered schema keys, got %#v", b.Diagnostics)
	}
}

func TestParsePolicyDiagnostics(t *testing.T) {
	// Nil / empty / null / empty-mapping cases produce 0 diagnostics.
	if p, diags := ParsePolicy(nil); len(diags) != 0 || p.RequireVersion != "" {
		t.Fatalf("ParsePolicy(nil) = (%+v, %#v)", p, diags)
	}
	if _, diags := ParsePolicy(&Document{Path: "index.md"}); len(diags) != 0 {
		t.Fatalf("ParsePolicy(empty doc) expected 0 diags, got %#v", diags)
	}
	for _, raw := range []string{
		"---\nokf_version: \"0.3\"\nx-knopher:\n---\n",
		"---\nokf_version: \"0.3\"\nx-knopher: {}\n---\n",
	} {
		doc, _ := ParseDocumentBytes("index.md", []byte(raw), ParseOptions{})
		if _, diags := ParsePolicy(doc); len(diags) != 0 {
			t.Fatalf("expected 0 diags for %q, got %#v", raw, diags)
		}
	}

	// Non-mapping x-knopher values emit okf/invalid-policy.
	for _, raw := range []string{
		"---\nokf_version: \"0.3\"\nx-knopher: \"strict\"\n---\n",
		"---\nokf_version: \"0.3\"\nx-knopher: []\n---\n",
		"---\nokf_version: \"0.3\"\nx-knopher: \"\"\n---\n",
		"---\nokf_version: \"0.3\"\nx-knopher: 42\n---\n",
	} {
		doc, _ := ParseDocumentBytes("index.md", []byte(raw), ParseOptions{})
		_, diags := ParsePolicy(doc)
		if !hasDiag(diags, CodeInvalidPolicy, SeverityWarning, "index.md") {
			t.Errorf("expected okf/invalid-policy for %q, got %#v", raw, diags)
		}
	}

	// Comprehensive misconfigured x-knopher block loaded via LoadContext.
	dir := t.TempDir()
	writeFile(t, dir, "index.md", `---
okf_version: "0.3"
title: Bad Policy Bundle
x-knopher:
  require_version: 0.3
  require_root_fields: title
  require_fields: [title, 123, ""]
  forbid_fields: {}
  check_orphan: true
  check_orphans: "true"
  check_stale: 1
  check_links_from: ["../AGENTS.md"]
  rules:
    not/a-real-rule: error
    policy/orphan: fatal
    okf/stale-concept: true
    okf/invalid-policy: off
    okf/unknown-policy-key: off
---
# Index
`)
	writeFile(t, dir, "a.md", "---\ntype: Note\ntitle: A\n---\n# A\n")

	b, err := Load(dir, LoadOptions{AsOf: time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)})
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	// Valid element "title" in require_fields must still have been retained despite sibling bad entries.
	if len(b.EffectivePolicy.RequireFields) != 1 || b.EffectivePolicy.RequireFields[0] != "title" {
		t.Errorf("expected retained valid require_fields=[title], got %#v", b.EffectivePolicy.RequireFields)
	}

	var unknownKeyCount, invalidPolicyCount int
	for _, d := range b.Diagnostics {
		switch d.Code {
		case CodeUnknownPolicyKey:
			unknownKeyCount++
			if d.Path != "index.md" || d.Line == 0 || d.Severity != SeverityWarning {
				t.Errorf("unexpected okf/unknown-policy-key diag: %+v", d)
			}
		case CodeInvalidPolicy:
			invalidPolicyCount++
			if d.Path != "index.md" || d.Line == 0 || d.Severity != SeverityWarning {
				t.Errorf("unexpected okf/invalid-policy diag: %+v", d)
			}
		}
	}
	// Expect 2 unknown keys: check_orphan and rules.not/a-real-rule.
	if unknownKeyCount != 2 {
		t.Errorf("expected 2 okf/unknown-policy-key diagnostics, got %d: %#v", unknownKeyCount, b.Diagnostics)
	}
	// Expect invalid-policy diagnostics for:
	// require_version (float), require_root_fields (scalar), require_fields[1] (int),
	// require_fields[2] (blank), forbid_fields (mapping), check_orphans (string),
	// check_stale (int), check_links_from (forbidden), rules.policy/orphan (bad level),
	// rules.okf/stale-concept (bool), rules.okf/invalid-policy (off forbidden),
	// rules.okf/unknown-policy-key (off forbidden) = 12.
	if invalidPolicyCount != 12 {
		t.Errorf("expected 12 okf/invalid-policy diagnostics, got %d: %#v", invalidPolicyCount, b.Diagnostics)
	}

	// NoPolicy: true suppresses x-knopher parsing and its diagnostics completely.
	bNoPol, err := Load(dir, LoadOptions{NoPolicy: true})
	if err != nil {
		t.Fatalf("Load(NoPolicy) failed: %v", err)
	}
	if hasDiag(bNoPol.Diagnostics, CodeInvalidPolicy, SeverityWarning, "index.md") ||
		hasDiag(bNoPol.Diagnostics, CodeUnknownPolicyKey, SeverityWarning, "index.md") {
		t.Errorf("NoPolicy=true must ignore x-knopher completely, got %#v", bNoPol.Diagnostics)
	}

	// Non-mapping rules value (`rules: []`) and blank require_version / null list must behave cleanly.
	docBadRules, _ := ParseDocumentBytes("index.md", []byte("---\nokf_version: \"0.3\"\nx-knopher:\n  require_version: \"   \"\n  require_root_fields: null\n  rules: []\n---\n"), ParseOptions{})
	docBadRules.Path = "" // verify ParsePolicy defaults empty Path to "index.md"
	_, badRulesDiags := ParsePolicy(docBadRules)
	if !hasDiag(badRulesDiags, CodeInvalidPolicy, SeverityWarning, "index.md") || len(badRulesDiags) != 2 {
		t.Errorf("expected 2 okf/invalid-policy diags (blank require_version + list rules), got %#v", badRulesDiags)
	}
}

func TestTriStatePolicyAndRuleOverrides(t *testing.T) {
	// 1. Unit checks for RuleLevel, ParseRuleLevel, SetRule, and ApplyRuleOverrides.
	if lvl, ok := ParseRuleLevel("OFF"); !ok || lvl != RuleOff || !lvl.IsSet() || lvl.Enabled() {
		t.Errorf("ParseRuleLevel(OFF) = (%v, %v)", lvl, ok)
	}
	if lvl, ok := ParseRuleLevel("warning"); !ok || lvl != RuleWarning || !lvl.Enabled() || lvl.Severity(SeverityError) != SeverityWarning {
		t.Errorf("ParseRuleLevel(warning) = (%v, %v)", lvl, ok)
	}
	if lvl, ok := ParseRuleLevel("error"); !ok || lvl != RuleError || !lvl.Enabled() || lvl.Severity(SeverityWarning) != SeverityError {
		t.Errorf("ParseRuleLevel(error) = (%v, %v)", lvl, ok)
	}
	if _, ok := ParseRuleLevel("fatal"); ok {
		t.Errorf("ParseRuleLevel(fatal) should fail")
	}
	if RuleUnset.IsSet() || RuleUnset.Enabled() || RuleUnset.Severity(SeverityWarning) != SeverityWarning {
		t.Errorf("RuleUnset behavior unexpected")
	}
	var nilPol *Policy
	nilPol.SetRule(CodePolicyOrphan, RuleOff) // nil receiver must not panic
	var pSet Policy
	pSet.SetRule(CodePolicyOrphan, RuleError)
	pSet.SetRule(CodeUnresolvedLink, RuleOff)
	pSet.SetRule(CodePolicyForbiddenField, RuleWarning)
	pSet.SetRule(CodePolicyOrphan, RuleUnset)
	if pSet.RuleLevel(CodePolicyOrphan) != RuleUnset {
		t.Errorf("expected SetRule(RuleUnset) to clear rule, got %v", pSet.RuleLevel(CodePolicyOrphan))
	}
	filtered := pSet.ApplyRuleOverrides([]Diagnostic{
		{Code: CodeUnresolvedLink, Severity: SeverityWarning, Path: "a.md"},
		{Code: CodePolicyForbiddenField, Severity: SeverityError, Path: "a.md"},
		{Code: CodeStaleConcept, Severity: SeverityWarning, Path: "a.md"},
	})
	if len(filtered) != 2 || filtered[0].Code != CodePolicyForbiddenField || filtered[0].Severity != SeverityWarning || filtered[1].Code != CodeStaleConcept {
		t.Errorf("unexpected ApplyRuleOverrides result: %#v", filtered)
	}

	// 2. MergePolicy tri-state semantics & non-aliasing.
	base := Policy{
		CheckOrphans:       true,
		CheckIndexCoverage: true,
		FailOnUnresolved:   true,
		ForbidFields:       []string{"timestamp"},
		Rules: map[string]RuleLevel{
			CodePolicyUnindexedConcept: RuleError,
		},
	}
	overlay := Policy{
		CheckIndexCoverage: true, // must NOT downgrade base's RuleError!
		Rules: map[string]RuleLevel{
			CodePolicyOrphan:         RuleOff,     // disable orphan check only
			CodeUnresolvedFragment:   RuleWarning, // downgrade only fragments
			CodePolicyForbiddenField: RuleWarning, // downgrade forbidden-field from error
		},
	}
	merged := MergePolicy(base, overlay)
	if merged.CheckOrphans {
		t.Errorf("expected CheckOrphans=false after RuleOff overlay")
	}
	if !merged.CheckIndexCoverage || merged.RuleLevel(CodePolicyUnindexedConcept) != RuleError {
		t.Errorf("overlay CheckIndexCoverage=true must not downgrade base RuleError; got %+v", merged)
	}
	if merged.FailOnUnresolved {
		t.Errorf("expected FailOnUnresolved=false when unresolved-fragment was downgraded")
	}
	if merged.RuleLevel(CodeUnresolvedLink) != RuleError || merged.RuleLevel(CodeUnresolvedFragment) != RuleWarning {
		t.Errorf("unexpected unresolved rule levels: link=%v frag=%v",
			merged.RuleLevel(CodeUnresolvedLink), merged.RuleLevel(CodeUnresolvedFragment))
	}
	if merged.RuleLevel(CodePolicyForbiddenField) != RuleWarning {
		t.Errorf("expected forbidden-field=warning, got %v", merged.RuleLevel(CodePolicyForbiddenField))
	}

	// Mutating base/overlay maps after MergePolicy must not affect merged.
	base.Rules[CodePolicyOrphan] = RuleError
	overlay.Rules[CodePolicyForbiddenField] = RuleError
	if merged.RuleLevel(CodePolicyOrphan) != RuleOff || merged.RuleLevel(CodePolicyForbiddenField) != RuleWarning {
		t.Errorf("MergePolicy aliased input Rules map")
	}

	// Re-enabling a base-disabled rule via legacy bool overlay works.
	reEnabled := MergePolicy(
		Policy{Rules: map[string]RuleLevel{CodePolicyOrphan: RuleOff}},
		Policy{CheckOrphans: true},
	)
	if !reEnabled.CheckOrphans || reEnabled.RuleLevel(CodePolicyOrphan) != RuleWarning {
		t.Errorf("expected CheckOrphans=true to re-enable base RuleOff, got %+v", reEnabled)
	}

	// 3. End-to-end Load: x-knopher with rules: before boolean keys + selective overlay overrides.
	dir := t.TempDir()
	writeFile(t, dir, "index.md", `---
okf_version: "0.3"
title: Tri-State Bundle
x-knopher:
  rules:
    policy/unindexed-concept: error
    okf/stale-concept: error
  check_orphans: true
  check_index_coverage: true
  forbid_fields: [timestamp]
  fail_on_unresolved: true
---
# Index
* [Linked](linked.md)
`)
	writeFile(t, dir, "linked.md", `---
type: Note
title: Linked
timestamp: "2026-01-01"
stale_after: "2026-01-01"
---
# Linked

See [broken](missing.md) and [bad anchor](#no-such-heading).
`)
	writeFile(t, dir, "orphan.md", "---\ntype: Note\ntitle: Orphan\n---\n# Orphan\n")

	var callerOverlay Policy
	callerOverlay.SetRule(CodePolicyOrphan, RuleOff)
	callerOverlay.SetRule(CodePolicyForbiddenField, RuleWarning)
	callerOverlay.SetRule(CodeUnresolvedFragment, RuleWarning)

	b, err := Load(dir, LoadOptions{
		AsOf:   time.Date(2026, 6, 15, 0, 0, 0, 0, time.UTC),
		Policy: callerOverlay,
	})
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	// policy/orphan disabled by overlay without losing other x-knopher rules.
	if hasDiag(b.Diagnostics, CodePolicyOrphan, SeverityWarning, "orphan.md") ||
		hasDiag(b.Diagnostics, CodePolicyOrphan, SeverityError, "orphan.md") {
		t.Errorf("expected policy/orphan to be disabled, got %#v", b.Diagnostics)
	}
	// policy/forbidden-field still runs from x-knopher, downgraded to warning by overlay!
	if !hasDiag(b.Diagnostics, CodePolicyForbiddenField, SeverityWarning, "linked.md") {
		t.Errorf("expected policy/forbidden-field downgraded to warning, got %#v", b.Diagnostics)
	}
	// policy/unindexed-concept escalated to error via x-knopher.rules (even though check_index_coverage: true appeared after rules:).
	if !hasDiag(b.Diagnostics, CodePolicyUnindexedConcept, SeverityError, "index.md") {
		t.Errorf("expected policy/unindexed-concept escalated to error, got %#v", b.Diagnostics)
	}
	// okf/stale-concept enabled and escalated to error via x-knopher.rules!
	if !hasDiag(b.Diagnostics, CodeStaleConcept, SeverityError, "linked.md") {
		t.Errorf("expected okf/stale-concept escalated to error, got %#v", b.Diagnostics)
	}
	// okf/unresolved-link stays error (from fail_on_unresolved: true).
	if !hasDiag(b.Diagnostics, CodeUnresolvedLink, SeverityError, "linked.md") {
		t.Errorf("expected okf/unresolved-link at error, got %#v", b.Diagnostics)
	}
	// okf/unresolved-fragment downgraded to warning by overlay!
	if !hasDiag(b.Diagnostics, CodeUnresolvedFragment, SeverityWarning, "linked.md") {
		t.Errorf("expected okf/unresolved-fragment downgraded to warning, got %#v", b.Diagnostics)
	}

	// 4. fail_on_unresolved: false in x-knopher keeps unresolved links as warnings (never suppresses them!).
	dirFalse := t.TempDir()
	writeFile(t, dirFalse, "index.md", "---\nokf_version: \"0.3\"\nx-knopher:\n  fail_on_unresolved: false\n  check_orphans: false\n---\n")
	writeFile(t, dirFalse, "a.md", "---\ntype: Note\n---\nSee [broken](missing.md).\n")
	bFalse, err := Load(dirFalse, LoadOptions{})
	if err != nil {
		t.Fatalf("Load fail_on_unresolved:false failed: %v", err)
	}
	if !hasDiag(bFalse.Diagnostics, CodeUnresolvedLink, SeverityWarning, "a.md") {
		t.Errorf("fail_on_unresolved: false must keep okf/unresolved-link as warning, got %#v", bFalse.Diagnostics)
	}
	if hasDiag(bFalse.Diagnostics, CodePolicyOrphan, SeverityWarning, "a.md") {
		t.Errorf("check_orphans: false must disable policy/orphan, got %#v", bFalse.Diagnostics)
	}
}

func TestDedicatedIODiagnosticCodes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX chmod 0000 permission test skipped on Windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("POSIX chmod 0000 permission test skipped when running as root")
	}

	// 1. Unreadable subdirectory + unreadable concept file + real broken symlink.
	dir := t.TempDir()
	writeFile(t, dir, "index.md", "---\nokf_version: \"0.3\"\ntitle: IO Test\n---\n")
	writeFile(t, dir, "good.md", "---\ntype: Note\ntitle: Good\n---\n# Good\n")
	writeFile(t, dir, "unreadable.md", "---\ntype: Note\ntitle: Secret\n---\n# Secret\n")
	writeFile(t, dir, "locked/nested.md", "---\ntype: Note\ntitle: Nested\n---\n")
	if err := os.Symlink("does-not-exist.md", filepath.Join(dir, "broken.md")); err != nil {
		t.Fatalf("symlink broken.md: %v", err)
	}

	lockedDir := filepath.Join(dir, "locked")
	unreadableFile := filepath.Join(dir, "unreadable.md")
	if err := os.Chmod(lockedDir, 0o000); err != nil {
		t.Fatalf("chmod locked dir: %v", err)
	}
	defer os.Chmod(lockedDir, 0o755)
	if err := os.Chmod(unreadableFile, 0o000); err != nil {
		t.Fatalf("chmod unreadable.md: %v", err)
	}
	defer os.Chmod(unreadableFile, 0o644)

	b, err := Load(dir, LoadOptions{})
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	// Walk error on locked/ emits okf/io-error (error), NOT okf/symlink-broken!
	if !hasDiag(b.Diagnostics, CodeIOError, SeverityError, "locked") {
		t.Errorf("expected okf/io-error on unreadable directory 'locked', got %#v", b.Diagnostics)
	}
	if hasDiag(b.Diagnostics, CodeSymlinkBroken, SeverityWarning, "locked") {
		t.Errorf("unreadable directory must not emit okf/symlink-broken: %#v", b.Diagnostics)
	}

	// File read error on unreadable.md emits okf/io-error (error), NOT okf/invalid-frontmatter!
	if !hasDiag(b.Diagnostics, CodeIOError, SeverityError, "unreadable.md") {
		t.Errorf("expected okf/io-error on unreadable.md, got %#v", b.Diagnostics)
	}
	if hasDiag(b.Diagnostics, frontmatter.CodeSyntaxError, SeverityError, "unreadable.md") {
		t.Errorf("unreadable.md must not emit okf/invalid-frontmatter: %#v", b.Diagnostics)
	}

	// Actual broken symlink still emits okf/symlink-broken!
	if !hasDiag(b.Diagnostics, CodeSymlinkBroken, SeverityWarning, "broken.md") {
		t.Errorf("expected real broken symlink to emit okf/symlink-broken, got %#v", b.Diagnostics)
	}
	// Good file still loads cleanly.
	if _, ok := b.ConceptByPath["good.md"]; !ok {
		t.Errorf("expected good.md to load despite sibling I/O errors")
	}

	// 2. Unreadable root index.md emits okf/io-error (error), NOT okf/invalid-frontmatter!
	dirRoot := t.TempDir()
	writeFile(t, dirRoot, "index.md", "---\nokf_version: \"0.3\"\n---\n")
	writeFile(t, dirRoot, "note.md", "---\ntype: Note\n---\n")
	idxPath := filepath.Join(dirRoot, "index.md")
	if err := os.Chmod(idxPath, 0o000); err != nil {
		t.Fatalf("chmod index.md: %v", err)
	}
	defer os.Chmod(idxPath, 0o644)

	bRoot, err := Load(dirRoot, LoadOptions{})
	if err != nil {
		t.Fatalf("Load(unreadable index.md) failed: %v", err)
	}
	if !hasDiag(bRoot.Diagnostics, CodeIOError, SeverityError, "index.md") {
		t.Errorf("expected okf/io-error on unreadable index.md, got %#v", bRoot.Diagnostics)
	}
	if hasDiag(bRoot.Diagnostics, frontmatter.CodeSyntaxError, SeverityError, "index.md") {
		t.Errorf("unreadable index.md must not emit okf/invalid-frontmatter: %#v", bRoot.Diagnostics)
	}
	for _, d := range bRoot.Diagnostics {
		if d.Code == CodeIOError && d.Path == "index.md" && !strings.Contains(d.Message, "cannot read index.md") {
			t.Errorf("unexpected index.md io-error message: %q", d.Message)
		}
	}
}

func TestXKnopherCannotWeakenIOAndFileTooLargeRules(t *testing.T) {
	// 1. ParsePolicy rejects off and warning for okf/io-error and okf/file-too-large without recording them.
	for _, tc := range []struct {
		code  string
		level string
	}{
		{CodeIOError, "off"},
		{CodeIOError, "warning"},
		{CodeFileTooLarge, "off"},
		{CodeFileTooLarge, "warning"},
	} {
		raw := "---\nokf_version: \"0.3\"\nx-knopher:\n  rules:\n    " + tc.code + ": " + tc.level + "\n---\n"
		doc, _ := ParseDocumentBytes("index.md", []byte(raw), ParseOptions{})
		pol, diags := ParsePolicy(doc)
		if !hasDiag(diags, CodeInvalidPolicy, SeverityWarning, "index.md") {
			t.Errorf("expected okf/invalid-policy for %s: %s, got %#v", tc.code, tc.level, diags)
		}
		if got := pol.RuleLevel(tc.code); got != RuleUnset {
			t.Errorf("expected %s to remain unset after rejected %s override, got %q", tc.code, tc.level, got)
		}
	}

	// 2. Explicit error level for okf/io-error and okf/file-too-large is permitted without diagnostics.
	docErrLvl, _ := ParseDocumentBytes("index.md", []byte("---\nokf_version: \"0.3\"\nx-knopher:\n  rules:\n    okf/io-error: error\n    okf/file-too-large: error\n---\n"), ParseOptions{})
	polErrLvl, errLvlDiags := ParsePolicy(docErrLvl)
	if len(errLvlDiags) != 0 {
		t.Errorf("expected 0 diagnostics when keeping io-error/file-too-large at error, got %#v", errLvlDiags)
	}
	if polErrLvl.RuleLevel(CodeIOError) != RuleError || polErrLvl.RuleLevel(CodeFileTooLarge) != RuleError {
		t.Errorf("expected RuleError for io-error and file-too-large, got %+v", polErrLvl.Rules)
	}

	// 3. End-to-end Load: bundle cannot suppress or downgrade okf/file-too-large on an oversized file.
	for _, lvl := range []string{"off", "warning"} {
		dir := t.TempDir()
		writeFile(t, dir, "index.md", "---\nokf_version: \"0.3\"\nx-knopher:\n  rules:\n    okf/file-too-large: "+lvl+"\n---\n")
		writeFile(t, dir, "huge.md", "---\ntype: Note\n---\n"+strings.Repeat("x", 512)+"\n")
		b, err := Load(dir, LoadOptions{MaxFileBytes: 256})
		if err != nil {
			t.Fatalf("Load(file-too-large=%s) failed: %v", lvl, err)
		}
		if !hasDiag(b.Diagnostics, CodeInvalidPolicy, SeverityWarning, "index.md") {
			t.Errorf("expected okf/invalid-policy for file-too-large=%s, got %#v", lvl, b.Diagnostics)
		}
		if !hasDiag(b.Diagnostics, CodeFileTooLarge, SeverityError, "huge.md") {
			t.Errorf("expected okf/file-too-large at SeverityError despite x-knopher %s attempt, got %#v", lvl, b.Diagnostics)
		}
	}

	// 4. End-to-end Load: bundle cannot suppress or downgrade okf/io-error on an unreadable file.
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		return
	}
	for _, lvl := range []string{"off", "warning"} {
		dir := t.TempDir()
		writeFile(t, dir, "index.md", "---\nokf_version: \"0.3\"\nx-knopher:\n  rules:\n    okf/io-error: "+lvl+"\n---\n")
		writeFile(t, dir, "secret.md", "---\ntype: Note\n---\n")
		secretPath := filepath.Join(dir, "secret.md")
		if err := os.Chmod(secretPath, 0o000); err != nil {
			t.Fatalf("chmod secret.md: %v", err)
		}
		defer os.Chmod(secretPath, 0o644)

		b, err := Load(dir, LoadOptions{})
		if err != nil {
			t.Fatalf("Load(io-error=%s) failed: %v", lvl, err)
		}
		if !hasDiag(b.Diagnostics, CodeInvalidPolicy, SeverityWarning, "index.md") {
			t.Errorf("expected okf/invalid-policy for io-error=%s, got %#v", lvl, b.Diagnostics)
		}
		if !hasDiag(b.Diagnostics, CodeIOError, SeverityError, "secret.md") {
			t.Errorf("expected okf/io-error at SeverityError despite x-knopher %s attempt, got %#v", lvl, b.Diagnostics)
		}
	}
}
