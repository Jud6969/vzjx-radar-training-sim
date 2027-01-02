// util/resources_own.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

package util

import (
	"embed"
	"io/fs"
)

// ownResources holds the resource files that this project adds to vice's.
// Installed copies download the files in the resources directory from vice's
// storage, which has only vice's own, so these are built into the program.
//
//go:embed own
var ownResources embed.FS

// withOwnResources returns vice's resources with ownResources added to them.
func withOwnResources(base fs.StatFS) fs.StatFS {
	own, err := fs.Sub(ownResources, "own")
	if err != nil {
		panic(err)
	}
	return overlayFS{base: base, overlay: own, opened: &pathSet{}}
}
