package panel

import (
	"bytes"
	"encoding/binary"
	"math"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The original panel plays its key beeps through WebAudio (useSoundEffects.ts):
// a triangle oscillator swept down a little, a band-pass around 1.3x the base
// frequency, a short noise tick and an exponential decay. The engine only
// sends "copy" / "paste", so the UI synthesizes the same two sounds with
// winmm's PlaySound from an in-memory WAV.
var (
	winmmDLL       = windows.NewLazySystemDLL("winmm.dll")
	procPlaySoundW = winmmDLL.NewProc("PlaySoundW")
)

const (
	sndSync      = 0x0000
	sndNoDefault = 0x0002
	sndMemory    = 0x0004
)

// PlaySound plays the copy or paste cue if the user enabled sound effects.
// It reads the settings map, so call it on the UI thread.
func (p *Panel) PlaySound(kind string) {
	if !strings.EqualFold(strings.TrimSpace(p.settings["app.sound_enabled"]), "true") {
		return
	}
	if kind == "paste" {
		// app.sound_paste_enabled defaults to true.
		if v, ok := p.settings["app.sound_paste_enabled"]; ok && !strings.EqualFold(v, "true") {
			return
		}
	}
	if kind != "copy" && kind != "paste" {
		return
	}
	master := 0.7
	if v := p.settings["app.sound_volume"]; v != "" {
		if n, err := strconv.ParseFloat(v, 64); err == nil {
			master = n / 100
		}
	}
	master = math.Max(0, math.Min(1, master))
	if master <= 0 {
		return
	}

	go func() {
		if kind == "copy" {
			playBeep(0.06, 500, math.Min(1, master*0.8))
			return
		}
		playBeep(0.09, 950, math.Min(1, master*0.9))
		time.Sleep(110 * time.Millisecond)
		playBeep(0.075, 1150, math.Min(1, master*0.75))
	}()
}

func playBeep(durationSec, baseHz, volume float64) {
	wav := buildBeepWAV(durationSec, baseHz, volume)
	if len(wav) == 0 {
		return
	}
	// PlaySoundW takes UTF-16; packing the byte stream keeps the sample data
	// byte-for-byte (each byte becomes one 16-bit code unit).
	u16 := make([]uint16, len(wav)+1)
	for i, b := range wav {
		u16[i] = uint16(b)
	}
	procPlaySoundW.Call(
		uintptr(unsafe.Pointer(&u16[0])),
		0,
		uintptr(sndMemory|sndNoDefault|sndSync),
	)
	runtime.KeepAlive(u16)
	runtime.KeepAlive(wav)
}

// buildBeepWAV synthesizes the beep as 44.1 kHz mono 16-bit PCM.
func buildBeepWAV(durationSec, baseHz, volume float64) []byte {
	const sampleRate = 44100
	n := int(durationSec * sampleRate)
	if n < 64 || volume <= 0 {
		return nil
	}

	startHz := baseHz * 1.25
	endHz := math.Max(80, baseHz*0.92)
	sweep := math.Min(0.18, durationSec*0.25)
	mid := math.Min(0.08, durationSec*0.2)
	attack := math.Min(0.004, durationSec*0.1)
	noiseDur := math.Min(0.03, durationSec*0.1)

	// RBJ band-pass (constant skirt gain) at 1.3x base, Q=6.
	fc := math.Min(4000, baseHz*1.3)
	w0 := 2 * math.Pi * fc / sampleRate
	alpha := math.Sin(w0) / (2 * 6)
	a0 := 1 + alpha
	b0 := alpha / a0
	b2 := -alpha / a0
	a1 := -2 * math.Cos(w0) / a0
	a2 := (1 - alpha) / a0

	// One-pole high-pass for the noise tick.
	hpRC := 1 / (2 * math.Pi * 1500)
	hpAlpha := hpRC / (hpRC + 1/float64(sampleRate))

	phase := 0.0
	x1, x2, y1, y2 := 0.0, 0.0, 0.0, 0.0
	prevNoiseIn, prevNoiseOut := 0.0, 0.0
	rng := uint32(0x9E3779B9)
	data := make([]byte, n*2)

	for i := 0; i < n; i++ {
		t := float64(i) / sampleRate
		f := endHz
		if t < sweep && sweep > 0 {
			f = startHz * math.Pow(endHz/startHz, t/sweep)
		}
		phase += 2 * math.Pi * f / sampleRate
		if phase > 2*math.Pi {
			phase -= 2 * math.Pi
		}
		// Triangle wave in [-1, 1].
		osc := 2 / math.Pi * math.Asin(math.Sin(phase))

		y := b0*osc + b2*x2 - a1*y1 - a2*y2
		x2, x1 = x1, osc
		y2, y1 = y1, y

		var env float64
		switch {
		case t < attack:
			env = volume * t / attack
		case t < mid:
			x := (t - attack) / math.Max(mid-attack, 1e-6)
			env = volume * math.Pow(0.35, x)
		default:
			x := (t - mid) / math.Max(durationSec-mid, 1e-6)
			env = volume * 0.35 * math.Pow(1e-4/(volume*0.35), x)
		}

		sample := y * env
		if t < noiseDur {
			rng ^= rng << 13
			rng ^= rng >> 17
			rng ^= rng << 5
			white := float64(int32(rng)) / float64(math.MaxInt32)
			hp := hpAlpha * (prevNoiseOut + white - prevNoiseIn)
			prevNoiseIn, prevNoiseOut = white, hp
			sample += hp * volume * 0.25 * (1 - t/noiseDur)
		}

		sample = math.Max(-0.95, math.Min(0.95, sample))
		binary.LittleEndian.PutUint16(data[i*2:], uint16(int16(sample*32767)))
	}

	var buf bytes.Buffer
	buf.WriteString("RIFF")
	binary.Write(&buf, binary.LittleEndian, uint32(36+len(data)))
	buf.WriteString("WAVEfmt ")
	binary.Write(&buf, binary.LittleEndian, uint32(16))
	binary.Write(&buf, binary.LittleEndian, uint16(1))
	binary.Write(&buf, binary.LittleEndian, uint16(1))
	binary.Write(&buf, binary.LittleEndian, uint32(sampleRate))
	binary.Write(&buf, binary.LittleEndian, uint32(sampleRate*2))
	binary.Write(&buf, binary.LittleEndian, uint16(2))
	binary.Write(&buf, binary.LittleEndian, uint16(16))
	buf.WriteString("data")
	binary.Write(&buf, binary.LittleEndian, uint32(len(data)))
	buf.Write(data)
	return buf.Bytes()
}
