package okf

import "strings"

// SpecVersion represents a parsed OKF specification version declared in
// bundle-root index.md (or an unversioned bundle when Declared is false).
type SpecVersion struct {
	Raw       string // Trimmed raw version string (empty when undeclared).
	Major     int    // Parsed major version when Parsed is true.
	Minor     int    // Parsed minor version when Parsed is true.
	Patch     int    // Parsed patch version when HasPatch is true.
	HasPatch  bool   // True when a numeric patch component was present (e.g. "0.3.1").
	Parsed    bool   // True when Raw matched numeric major.minor[.patch].
	Declared  bool   // True when Raw is non-empty.
	Known     bool   // True when Raw is a recognized OKF version (0.1, 0.2, or 0.3 line).
	Supported bool   // True when knopher natively supports this version (unversioned, 0.1, 0.2, or 0.3 line).
}

// ParseSpecVersion parses an okf_version string into a structured SpecVersion.
// An empty or whitespace-only string returns an unversioned SpecVersion with
// Supported=true and Declared=false. Known minor lines are 0.1, 0.2, and 0.3
// (with optional numeric patch components such as "0.3.1"). Any other non-empty
// value returns Supported=false while keeping best-effort 0.3 runtime behavior.
func ParseSpecVersion(raw string) SpecVersion {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return SpecVersion{
			Supported: true,
		}
	}

	sv := SpecVersion{
		Raw:      trimmed,
		Declared: true,
	}

	major, minor, patch, hasPatch, ok := parseNumericVersion(trimmed)
	if !ok {
		return sv
	}
	sv.Major = major
	sv.Minor = minor
	sv.Patch = patch
	sv.HasPatch = hasPatch
	sv.Parsed = true

	if major == 0 && (minor == 1 || minor == 2 || minor == 3) {
		sv.Known = true
		sv.Supported = true
	}
	return sv
}

// SpecVersionFromMode returns a canonical SpecVersion matching a legacy
// VersionMode constant.
func SpecVersionFromMode(mode VersionMode) SpecVersion {
	switch mode {
	case VersionLegacy:
		return ParseSpecVersion("0.2")
	case Version03:
		return ParseSpecVersion("0.3")
	default:
		return ParseSpecVersion("")
	}
}

// Mode returns the backward-compatible VersionMode corresponding to v.
// Unsupported declared versions fall back to Version03 for forward-compatible
// best-effort loading while emitting okf/unsupported-version.
func (v SpecVersion) Mode() VersionMode {
	if !v.Declared {
		return VersionUnversioned
	}
	if v.Known && v.Major == 0 && (v.Minor == 1 || v.Minor == 2) {
		return VersionLegacy
	}
	return Version03
}

// String returns the raw declared version, or "unversioned" when undeclared.
func (v SpecVersion) String() string {
	if !v.Declared {
		return "unversioned"
	}
	return v.Raw
}

// RequiresConceptType reports whether non-reserved Markdown files lacking
// frontmatter or a string `type` key are conformance errors (OKF 0.1 / 0.2).
func (v SpecVersion) RequiresConceptType() bool {
	return v.Mode() == VersionLegacy
}

// SkipsNonConcepts reports whether non-reserved Markdown files lacking
// frontmatter or a string `type` key are silently skipped as non-concepts.
func (v SpecVersion) SkipsNonConcepts() bool {
	return !v.RequiresConceptType()
}

// AllowsBareRootPathFallback reports whether bare frontmatter path fields
// without a leading '/' may fall back to bundle-root resolution (OKF 0.1 / 0.2
// or unversioned bundles).
func (v SpecVersion) AllowsBareRootPathFallback() bool {
	return v.Mode() != Version03
}

// AllowsLegacyTimestamps reports whether the v0.1 top-level `timestamp`
// fallback for `generated.at` is enabled (OKF 0.1 / 0.2 or unversioned bundles).
func (v SpecVersion) AllowsLegacyTimestamps() bool {
	return v.Mode() != Version03
}

func parseNumericVersion(s string) (major, minor, patch int, hasPatch, ok bool) {
	parts := strings.Split(s, ".")
	if len(parts) != 2 && len(parts) != 3 {
		return 0, 0, 0, false, false
	}
	major, ok = parseNonNegInt(parts[0])
	if !ok {
		return 0, 0, 0, false, false
	}
	minor, ok = parseNonNegInt(parts[1])
	if !ok {
		return 0, 0, 0, false, false
	}
	if len(parts) == 3 {
		patch, ok = parseNonNegInt(parts[2])
		if !ok {
			return 0, 0, 0, false, false
		}
		hasPatch = true
	}
	return major, minor, patch, hasPatch, true
}

func parseNonNegInt(seg string) (int, bool) {
	if len(seg) == 0 || (len(seg) > 1 && seg[0] == '0') {
		return 0, false
	}
	const maxComponent = 1_000_000_000
	val := 0
	for i := 0; i < len(seg); i++ {
		c := seg[i]
		if c < '0' || c > '9' {
			return 0, false
		}
		val = val*10 + int(c-'0')
		if val > maxComponent {
			return 0, false
		}
	}
	return val, true
}
