package media

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"math"
)

// An image is read at up to placeholderSamples points per side and averaged
// into up to placeholderGrid cells per side before it is encoded.
const (
	placeholderGrid    = 32
	placeholderSamples = 256
	blurhashX          = 4
	blurhashY          = 3
)

// placeholder computes the blurhash and dominant colour ("#rrggbb") of a JPEG
// or PNG. Both are empty for other types, for data that does not decode, and
// for images with transparency, which would show the placeholder through them
// after loading.
func placeholder(data []byte, mime string) (hash, dominant string) {
	if mime != "image/jpeg" && mime != "image/png" {
		return "", ""
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return "", ""
	}
	grid, gw, gh, dominantColor, ok := sampleImage(img)
	if !ok {
		return "", ""
	}
	return blurhash(grid, gw, gh), dominantColor
}

// sampleImage reads at most placeholderSamples points per side, so the cost
// stays flat for large uploads, and averages them into a grid of at most
// placeholderGrid cells per side. The dominant colour is the mean of the
// fullest bucket when each channel is cut to its top four bits.
func sampleImage(img image.Image) (grid [][3]float64, gw, gh int, dominant string, ok bool) {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w < 1 || h < 1 {
		return nil, 0, 0, "", false
	}
	gw, gh = min(w, placeholderGrid), min(h, placeholderGrid)
	sw, sh := min(w, placeholderSamples), min(h, placeholderSamples)
	grid = make([][3]float64, gw*gh)
	counts := make([]int, gw*gh)
	type bucket struct {
		n       int
		r, g, b int
	}
	buckets := map[int]*bucket{}
	for sy := range sh {
		y := b.Min.Y + sy*h/sh
		for sx := range sw {
			x := b.Min.X + sx*w/sw
			c := color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
			if c.A != 0xff {
				return nil, 0, 0, "", false
			}
			cell := (sy*gh/sh)*gw + sx*gw/sw
			grid[cell][0] += float64(c.R)
			grid[cell][1] += float64(c.G)
			grid[cell][2] += float64(c.B)
			counts[cell]++
			key := int(c.R>>4)<<8 | int(c.G>>4)<<4 | int(c.B>>4)
			bk := buckets[key]
			if bk == nil {
				bk = &bucket{}
				buckets[key] = bk
			}
			bk.n++
			bk.r += int(c.R)
			bk.g += int(c.G)
			bk.b += int(c.B)
		}
	}
	for i := range grid {
		n := float64(counts[i])
		grid[i] = [3]float64{grid[i][0] / n, grid[i][1] / n, grid[i][2] / n}
	}
	var best *bucket
	bestKey := 0
	for key, bk := range buckets {
		// Ties go to the lowest key so the result does not depend on map order.
		if best == nil || bk.n > best.n || bk.n == best.n && key < bestKey {
			best, bestKey = bk, key
		}
	}
	dominant = fmt.Sprintf("#%02x%02x%02x", best.r/best.n, best.g/best.n, best.b/best.n)
	return grid, gw, gh, dominant, true
}

const base83Chars = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz#$%*+,-.:;=?@[]^_{|}~"

// blurhash encodes a grid of sRGB colours with the reference algorithm from
// https://github.com/woltapp/blurhash, at blurhashX by blurhashY components.
func blurhash(grid [][3]float64, w, h int) string {
	factors := make([][3]float64, 0, blurhashX*blurhashY)
	for j := range blurhashY {
		for i := range blurhashX {
			norm := 2.0
			if i == 0 && j == 0 {
				norm = 1
			}
			var f [3]float64
			for y := range h {
				for x := range w {
					basis := math.Cos(math.Pi*float64(i)*float64(x)/float64(w)) * math.Cos(math.Pi*float64(j)*float64(y)/float64(h))
					c := grid[y*w+x]
					f[0] += basis * srgbToLinear(c[0])
					f[1] += basis * srgbToLinear(c[1])
					f[2] += basis * srgbToLinear(c[2])
				}
			}
			scale := norm / float64(w*h)
			factors = append(factors, [3]float64{f[0] * scale, f[1] * scale, f[2] * scale})
		}
	}
	out := encode83(nil, (blurhashX-1)+(blurhashY-1)*9, 1)
	maxAC := 0.0
	for _, f := range factors[1:] {
		maxAC = max(maxAC, math.Abs(f[0]), math.Abs(f[1]), math.Abs(f[2]))
	}
	quantMax := int(max(0, min(82, math.Floor(maxAC*166-0.5))))
	maxValue := float64(quantMax+1) / 166
	out = encode83(out, quantMax, 1)
	dc := factors[0]
	out = encode83(out, linearToSRGB(dc[0])<<16|linearToSRGB(dc[1])<<8|linearToSRGB(dc[2]), 4)
	for _, f := range factors[1:] {
		q := func(v float64) int {
			return int(max(0, min(18, math.Floor(signPow(v/maxValue, 0.5)*9+9.5))))
		}
		out = encode83(out, q(f[0])*19*19+q(f[1])*19+q(f[2]), 2)
	}
	return string(out)
}

// encode83 appends value as length base83 digits, most significant first.
func encode83(out []byte, value, length int) []byte {
	start := len(out)
	out = append(out, make([]byte, length)...)
	for i := length - 1; i >= 0; i-- {
		out[start+i] = base83Chars[value%83]
		value /= 83
	}
	return out
}

func srgbToLinear(v float64) float64 {
	v /= 255
	if v <= 0.04045 {
		return v / 12.92
	}
	return math.Pow((v+0.055)/1.055, 2.4)
}

func linearToSRGB(v float64) int {
	v = max(0, min(1, v))
	if v <= 0.0031308 {
		return int(v*12.92*255 + 0.5)
	}
	return int((1.055*math.Pow(v, 1/2.4)-0.055)*255 + 0.5)
}

func signPow(v, exp float64) float64 {
	return math.Copysign(math.Pow(math.Abs(v), exp), v)
}
