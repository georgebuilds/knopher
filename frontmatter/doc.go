// Package frontmatter parses, inspects, formats, and splices Open Knowledge
// Format (OKF) v0.3 YAML 1.2 Core Schema frontmatter blocks in memory.
//
// It operates strictly on byte slices without touching the filesystem or
// pulling third-party dependencies. Unsupported YAML features (anchors,
// aliases, merge keys, custom tags, complex keys, directives) and duplicate
// keys return line-anchored *ParseError values with stable OKF rule codes.
package frontmatter
