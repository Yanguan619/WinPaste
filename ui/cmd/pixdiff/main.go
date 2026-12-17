// Command pixdiff compares two PNGs pixel by pixel and writes a heat map plus
// the numbers: how much of the picture differs, and where.
//
//	go run ./cmd/pixdiff -a legacy.png -b mine.png -out diff.png
package main

import (
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"log"
	"os"
	"sort"
)

func load(path string) image.Image {
	f, err := os.Open(path)
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		log.Fatalf("%s: %v", path, err)
	}
	return img
}

func rgbaAt(img image.Image, x, y int) color.RGBA {
	r, g, b, a := img.At(x, y).RGBA()
	return color.RGBA{uint8(r >> 8), uint8(g >> 8), uint8(b >> 8), uint8(a >> 8)}
}

func main() {
	ap := flag.String("a", "", "first png (baseline)")
	bp := flag.String("b", "", "second png")
	out := flag.String("out", "diff.png", "heat map output")
	thr := flag.Int("threshold", 16, "per-channel difference counted as a mismatch")
	flag.Parse()

	a, b := load(*ap), load(*bp)
	aw, ah := a.Bounds().Dx(), a.Bounds().Dy()
	bw, bh := b.Bounds().Dx(), b.Bounds().Dy()
	w, h := min(aw, bw), min(ah, bh)
	fmt.Printf("A: %dx%d   B: %dx%d   compared: %dx%d\n", aw, ah, bw, bh, w, h)

	diff := image.NewRGBA(image.Rect(0, 0, w, h))
	var sum int64
	var mismatch int
	// 每个块的失配像素数，用来指出"哪一区域不一样"。
	const cell = 16
	cols, rows := (w+cell-1)/cell, (h+cell-1)/cell
	grid := make([]int, cols*rows)

	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			pa, pb := rgbaAt(a, x, y), rgbaAt(b, x, y)
			d := absDiff(pa.R, pb.R) + absDiff(pa.G, pb.G) + absDiff(pa.B, pb.B)
			sum += int64(d)
			if d > *thr*3 {
				mismatch++
				grid[(y/cell)*cols+x/cell]++
				diff.SetRGBA(x, y, color.RGBA{255, 0, 0, 255})
			} else {
				// 差异越小越暗，保留底图轮廓便于对位。
				g := uint8(255 - min(d/3, 255))
				diff.SetRGBA(x, y, color.RGBA{g, g, g, 255})
			}
		}
	}

	total := w * h
	fmt.Printf("mean abs diff / px: %.2f (0-765)\n", float64(sum)/float64(total))
	fmt.Printf("pixels over threshold: %d / %d = %.2f%%\n", mismatch, total,
		100*float64(mismatch)/float64(total))

	type region struct{ col, row, n int }
	var regions []region
	for i, n := range grid {
		if n > 0 {
			regions = append(regions, region{i % cols, i / cols, n})
		}
	}
	sort.Slice(regions, func(i, j int) bool { return regions[i].n > regions[j].n })
	fmt.Println("worst 12 blocks (16x16 px each), by mismatched pixels:")
	for i, r := range regions {
		if i >= 12 {
			break
		}
		fmt.Printf("  y=%3d..%3d  x=%3d..%3d   %3d px\n",
			r.row*cell, min(r.row*cell+cell, h), r.col*cell, min(r.col*cell+cell, w), r.n)
	}

	f, err := os.Create(*out)
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, diff); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("heat map: %s (red = differs)\n", *out)
}

func absDiff(a, b uint8) int {
	if a > b {
		return int(a - b)
	}
	return int(b - a)
}
