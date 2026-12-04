// genimages writes the channel's icon and splash PNGs (dark blue, accent ring).
package main

import (
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
)

func paint(w, h int, ring bool) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	top := color.RGBA{0x0F, 0x24, 0x47, 0xFF}
	bot := color.RGBA{0x0B, 0x1A, 0x33, 0xFF}
	for y := 0; y < h; y++ {
		t := float64(y) / float64(h)
		c := color.RGBA{
			uint8(float64(top.R)*(1-t) + float64(bot.R)*t),
			uint8(float64(top.G)*(1-t) + float64(bot.G)*t),
			uint8(float64(top.B)*(1-t) + float64(bot.B)*t), 0xFF}
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	if ring {
		cx, cy := float64(w)/2, float64(h)/2
		r := math.Min(cx, cy) * 0.55
		accent := color.RGBA{0x4C, 0x8D, 0xFF, 0xFF}
		text := color.RGBA{0xE6, 0xEE, 0xFF, 0xFF}
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				d := math.Hypot(float64(x)-cx, float64(y)-cy)
				if d < r && d > r*0.78 {
					img.SetRGBA(x, y, accent)
				}
				// A simple "N": two verticals and a diagonal.
				nx, ny := (float64(x)-cx)/r, (float64(y)-cy)/r
				if ny > -0.42 && ny < 0.42 {
					if math.Abs(nx+0.32) < 0.07 || math.Abs(nx-0.32) < 0.07 || math.Abs(nx-(ny*0.76)) < 0.07 {
						img.SetRGBA(x, y, text)
					}
				}
			}
		}
	}
	return img
}

func write(dir, name string, w, h int, ring bool) {
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		panic(err)
	}
	defer f.Close()
	if err := png.Encode(f, paint(w, h, ring)); err != nil {
		panic(err)
	}
}

func main() {
	dir := "channel/images"
	if len(os.Args) > 1 {
		dir = os.Args[1]
	}
	os.MkdirAll(dir, 0o755)
	write(dir, "icon_focus_hd.png", 336, 210, true)
	write(dir, "icon_focus_sd.png", 248, 140, true)
	write(dir, "splash_fhd.png", 1920, 1080, true)
	write(dir, "splash_hd.png", 1280, 720, true)
	write(dir, "splash_sd.png", 720, 480, true)
	write(dir, "tile_bg.png", 32, 32, false)
	writeNinePatch(filepath.Join(dir, "rounded.9.png"), 18)
	writeChime(filepath.Join(filepath.Dir(dir), "sounds", "chime.wav"))
}

// writeChime writes a short two-note PCM chime (16-bit mono, 22050 Hz).
func writeChime(path string) {
	os.MkdirAll(filepath.Dir(path), 0o755)
	const rate = 22050
	notes := []struct {
		freq float64
		dur  float64
	}{{880, 0.18}, {1174.66, 0.32}}
	var samples []int16
	for _, n := range notes {
		count := int(n.dur * rate)
		for i := 0; i < count; i++ {
			t := float64(i) / rate
			env := math.Min(1, float64(i)/(0.01*rate)) * math.Exp(-3*t/n.dur)
			v := math.Sin(2*math.Pi*n.freq*t)*0.6 + math.Sin(2*math.Pi*n.freq*2*t)*0.15
			samples = append(samples, int16(v*env*0.8*32767))
		}
	}
	f, err := os.Create(path)
	if err != nil {
		panic(err)
	}
	defer f.Close()
	dataLen := uint32(len(samples) * 2)
	hdr := []any{
		[]byte("RIFF"), uint32(36 + dataLen), []byte("WAVE"),
		[]byte("fmt "), uint32(16), uint16(1), uint16(1), uint32(rate), uint32(rate * 2), uint16(2), uint16(16),
		[]byte("data"), dataLen,
	}
	for _, h := range hdr {
		binary.Write(f, binary.LittleEndian, h)
	}
	binary.Write(f, binary.LittleEndian, samples)
}

// writeNinePatch writes a white rounded rectangle as a Roku 9-patch (1 px
// marker border: top/left black runs mark the stretchable middle). Posters
// tint it with blendColor, so one image serves every panel colour.
func writeNinePatch(path string, radius int) {
	size := radius*2 + 32 // content size; +2 for the marker border
	img := image.NewNRGBA(image.Rect(0, 0, size+2, size+2))
	white := color.NRGBA{0xFF, 0xFF, 0xFF, 0xFF}
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			// Distance from the nearest corner centre, for anti-aliased corners.
			cx, cy := float64(x)+0.5, float64(y)+0.5
			fr := float64(radius)
			dx, dy := 0.0, 0.0
			if cx < fr {
				dx = fr - cx
			} else if cx > float64(size)-fr {
				dx = cx - (float64(size) - fr)
			}
			if cy < fr {
				dy = fr - cy
			} else if cy > float64(size)-fr {
				dy = cy - (float64(size) - fr)
			}
			d := math.Hypot(dx, dy)
			a := 1.0
			if d > fr {
				a = 0
			} else if d > fr-1 {
				a = fr - d
			}
			c := white
			c.A = uint8(a * 255)
			img.SetNRGBA(x+1, y+1, c)
		}
	}
	black := color.NRGBA{0, 0, 0, 0xFF}
	for i := radius + 1; i <= size-radius; i++ {
		img.SetNRGBA(i, 0, black) // top: horizontal stretch
		img.SetNRGBA(0, i, black) // left: vertical stretch
	}
	f, err := os.Create(path)
	if err != nil {
		panic(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		panic(err)
	}
}
