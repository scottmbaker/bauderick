// Package bauderick is the root of the Bauderick serial terminal. It only
// holds the version, which has to live next to the VERSION file to embed it;
// the program itself is cmd/bauderick.
package bauderick

import (
	_ "embed"
	"strings"
)

//go:embed VERSION
var versionFile string

// Version is the content of the VERSION file, the one place that says which
// version this is.
var Version = strings.TrimSpace(versionFile)
