package orchestrator

import (
	"bytes"
	"fmt"
	"image"
	"image/draw"
	"image/gif"
	"image/png"
)

// gifFrame turns an animated GIF into one still PNG: frame n (from 1) drawn
// on the GIF's canvas over the frames before it, as a viewer shows it. Model
// APIs refuse animated GIFs ("Image is an animated GIF"), and a refused
// picture ended the task (run 01a250a5…ad4e: a member looking at a CTF
// GIF). It reports the number of frames; ok is false for a GIF of one frame,
// which goes as it is.
func gifFrame(data []byte, n int) (out []byte, frames int, ok bool, err error) {
	g, err := gif.DecodeAll(bytes.NewReader(data))
	if err != nil {
		return nil, 0, false, err
	}
	frames = len(g.Image)
	if frames <= 1 && n <= 1 {
		return nil, frames, false, nil
	}
	if n < 1 {
		n = 1
	}
	if n > frames {
		return nil, frames, false, fmt.Errorf("the GIF has %d frames; frame %d does not exist", frames, n)
	}
	w, h := g.Config.Width, g.Config.Height
	if w == 0 || h == 0 {
		b := g.Image[0].Bounds()
		w, h = b.Max.X, b.Max.Y
	}
	canvas := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < n; i++ {
		var keep *image.RGBA
		if i < n-1 && i < len(g.Disposal) && g.Disposal[i] == gif.DisposalPrevious {
			keep = image.NewRGBA(canvas.Bounds())
			copy(keep.Pix, canvas.Pix)
		}
		fr := g.Image[i]
		draw.Draw(canvas, fr.Bounds(), fr, fr.Bounds().Min, draw.Over)
		if i == n-1 {
			break
		}
		if i < len(g.Disposal) {
			switch g.Disposal[i] {
			case gif.DisposalBackground:
				draw.Draw(canvas, fr.Bounds(), image.Transparent, image.Point{}, draw.Src)
			case gif.DisposalPrevious:
				canvas = keep
			}
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, canvas); err != nil {
		return nil, frames, false, err
	}
	return b.Bytes(), frames, true, nil
}
