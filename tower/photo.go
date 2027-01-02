// tower/photo.go
// Copyright(c) vice contributors, licensed under the GNU Public License, Version 3.
// SPDX: GPL-3.0-only

package tower

import (
	"bytes"
	"image"
	"image/draw"
	_ "image/jpeg"

	av "github.com/mmp/vice/aviation"
	"github.com/mmp/vice/ground"
	"github.com/mmp/vice/log"
	"github.com/mmp/vice/renderer"
	"github.com/mmp/vice/util"
)

// background is the aerial photo of an airport. Its parts are decoded in the
// background and become textures as they get ready.
type background struct {
	airport  av.ICAOAirportCode
	photos   []ground.Photo
	textures []uint32 // 0 until the photo is ready
	decoded  chan decodedPhoto
}

type decodedPhoto struct {
	index   int
	pyramid []image.Image
}

func loadBackground(icao av.ICAOAirportCode, lg *log.Logger) *background {
	photos, err := ground.LoadPhotos(util.GetResourcesFS(), icao)
	if err != nil {
		lg.Errorf("%s: aerial photos: %v", icao, err)
	}
	bg := &background{
		airport:  icao,
		photos:   photos,
		textures: make([]uint32, len(photos)),
		decoded:  make(chan decodedPhoto, len(photos)),
	}
	for i, ph := range photos {
		go func() {
			defer lg.CatchAndReportCrash()
			if !util.ResourceExists(ph.File) {
				lg.Errorf("%s: no such aerial photo", ph.File)
				return
			}
			img, _, err := image.Decode(bytes.NewReader(util.LoadResourceBytes(ph.File)))
			if err != nil {
				lg.Errorf("%s: %v", ph.File, err)
				return
			}
			bg.decoded <- decodedPhoto{index: i, pyramid: makePyramid(img)}
		}()
	}
	return bg
}

// makePyramid returns the image and its successively halved versions, down to
// a single pixel.
func makePyramid(img image.Image) []image.Image {
	level := image.NewRGBA(image.Rect(0, 0, img.Bounds().Dx(), img.Bounds().Dy()))
	draw.Draw(level, level.Bounds(), img, img.Bounds().Min, draw.Src)
	pyramid := []image.Image{level}
	for level.Rect.Dx() > 1 || level.Rect.Dy() > 1 {
		w, h := level.Rect.Dx(), level.Rect.Dy()
		next := image.NewRGBA(image.Rect(0, 0, max(w/2, 1), max(h/2, 1)))
		for y := range next.Rect.Dy() {
			y0, y1 := 2*y*level.Stride, min(2*y+1, h-1)*level.Stride
			for x := range next.Rect.Dx() {
				x0, x1 := 4*(2*x), 4*min(2*x+1, w-1)
				for c := range 4 {
					sum := int(level.Pix[y0+x0+c]) + int(level.Pix[y0+x1+c]) +
						int(level.Pix[y1+x0+c]) + int(level.Pix[y1+x1+c])
					next.Pix[y*next.Stride+4*x+c] = uint8(sum / 4)
				}
			}
		}
		pyramid = append(pyramid, next)
		level = next
	}
	return pyramid
}

func (bg *background) destroy(r renderer.Renderer) {
	for _, id := range bg.textures {
		if id != 0 {
			r.DestroyTexture(id)
		}
	}
}

// draw draws the photos that are ready.
func (bg *background) draw(r renderer.Renderer, ap *ground.Airport, toWindow func(ground.Point) [2]float32,
	brightness float32, cb *renderer.CommandBuffer) {
	select {
	case d := <-bg.decoded: // at most one in a frame, since it takes a while
		bg.textures[d.index] = r.CreateTextureFromImages(d.pyramid, false)
	default:
	}

	tint := renderer.RGB{R: brightness, G: brightness, B: brightness}
	for i, ph := range bg.photos {
		if bg.textures[i] == 0 {
			continue
		}
		sw, ne := ap.PhotoCorners(ph)
		cb.EnableTexture(bg.textures[i])
		cb.VertexArray(cb.Float2Buffer([][2]float32{toWindow(sw), toWindow(ground.Point{ne[0], sw[1]}),
			toWindow(ne), toWindow(ground.Point{sw[0], ne[1]})}), 2, 2*4)
		cb.RGB32Array(cb.RGBBuffer([]renderer.RGB{tint, tint, tint, tint}), 3, 3*4)
		cb.TexCoordArray(cb.Float2Buffer([][2]float32{{0, 1}, {1, 1}, {1, 0}, {0, 0}}), 2, 2*4)
		cb.DrawQuads(cb.IntBuffer([]int32{0, 1, 2, 3}), 4)
	}
	cb.DisableVertexArray()
	cb.DisableColorArray()
	cb.DisableTexCoordArray()
	cb.DisableTexture()
}

// complete reports whether the whole background can be drawn.
func (bg *background) complete() bool {
	for _, id := range bg.textures {
		if id == 0 {
			return false
		}
	}
	return len(bg.photos) > 0
}
