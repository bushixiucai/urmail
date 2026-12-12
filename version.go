package urmail

import (
	_ "embed"
	"strings"
)

//go:embed VERSION
var embeddedVersion string

// CoreVersion returns the compile-time embedded urMail semantic version from the
// repository root VERSION file. It never depends on environment variables,
// ldflags, or git commit SHAs.
func CoreVersion() string {
	return strings.TrimPrefix(strings.TrimSpace(embeddedVersion), "v")
}
