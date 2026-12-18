package orchestrator

import (
	"bytes"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"testing"
)

func testGIF(t *testing.T, frames int) []byte {
	t.Helper()
	pal := color.Palette{color.White, color.Black, color.RGBA{255, 0, 0, 255}}
	g := &gif.GIF{Config: image.Config{Width: 4, Height: 4, ColorModel: pal}}
	for i := 0; i < frames; i++ {
		fr := image.NewPaletted(image.Rect(0, 0, 4, 4), pal)
		fr.SetColorIndex(i%4, 0, uint8(1+i%2))
		g.Image = append(g.Image, fr)
		g.Delay = append(g.Delay, 10)
		g.Disposal = append(g.Disposal, gif.DisposalNone)
	}
	var b bytes.Buffer
	if err := gif.EncodeAll(&b, g); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// Run 01a250a5…ad4e: an animated GIF went to the model as it was, the API
// refused it and the member's task ended. It now goes as one still frame.
func TestGIFFrame(t *testing.T) {
	still, frames, ok, err := gifFrame(testGIF(t, 3), 0)
	if err != nil || !ok || frames != 3 {
		t.Fatalf("animated: ok=%v frames=%d err=%v", ok, frames, err)
	}
	img, err := png.Decode(bytes.NewReader(still))
	if err != nil {
		t.Fatal(err)
	}
	if r, _, _, _ := img.At(0, 0).RGBA(); r != 0 {
		t.Fatalf("frame 1 has a black pixel at 0,0, got r=%d", r)
	}
	still, _, _, _ = gifFrame(testGIF(t, 3), 2)
	img, _ = png.Decode(bytes.NewReader(still))
	if r, g, _, _ := img.At(1, 0).RGBA(); r>>8 != 255 || g != 0 {
		t.Fatalf("frame 2 is drawn over frame 1 (red at 1,0)")
	}
	if _, _, _, err := gifFrame(testGIF(t, 3), 5); err == nil {
		t.Fatal("frame 5 of 3")
	}
	if _, frames, ok, err := gifFrame(testGIF(t, 1), 0); ok || err != nil || frames != 1 {
		t.Fatalf("a still GIF goes as it is: ok=%v frames=%d err=%v", ok, frames, err)
	}
}
