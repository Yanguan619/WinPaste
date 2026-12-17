//go:build windows && !noscreencapture

package shot

import "testing"

func TestBlendRegionAlphaMixesInk(t *testing.T) {
	w, h := 4, 1
	pix := make([]byte, w*h*4)
	for i := 0; i < w; i++ {
		pix[i*4+0] = 10
		pix[i*4+1] = 20
		pix[i*4+2] = 30
	}
	region, ok := snapshotRegion(pix, w, h, 0, 0, w, h)
	if !ok {
		t.Fatal("no region")
	}
	pix[0], pix[1], pix[2] = 210, 220, 230
	blendRegionAlpha(pix, w, region, 128)
	if got, want := pix[0], byte((210*128+10*127)/255); got != want {
		t.Fatalf("red = %d, want %d", got, want)
	}
	if got, want := pix[4], byte(10); got != want {
		t.Fatalf("unchanged pixel = %d, want %d", got, want)
	}
}
