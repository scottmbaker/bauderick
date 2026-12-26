// Package appinfo is the one place that says what the program is called.
package appinfo

import "bauderick"

const (
	// Name is the short name: the executable, the settings folder and the
	// prefix of the window classes are made from it.
	Name = "bauderick"
	// DisplayName is what windows, menus and messages show.
	DisplayName = "Bauderick"
)

// Version is shown in the About box. It comes from the VERSION file in the
// root of the repository; change it there.
var Version = bauderick.Version
