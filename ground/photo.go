// ground/photo.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

package ground

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"

	av "github.com/mmp/vice/aviation"
)

// Photo is an aerial photo of an airport and its surroundings. North is up,
// and both longitude and latitude are linear across it.
type Photo struct {
	File                     string // path in the resources
	West, South, East, North float64
}

// LoadPhotos returns the photos of an airport, those to draw first first. An
// airport may not have any.
func LoadPhotos(resources fs.FS, icao av.ICAOAirportCode) ([]Photo, error) {
	path := "ground/" + string(icao) + "-photos.json"
	contents, err := fs.ReadFile(resources, path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}
	var photos []Photo
	if err := json.Unmarshal(contents, &photos); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return photos, nil
}

// PhotoCorners returns the southwest and northeast corners of a photo.
func (ap *Airport) PhotoCorners(ph Photo) (Point, Point) {
	return ap.fromDegrees(ph.West, ph.South), ap.fromDegrees(ph.East, ph.North)
}
