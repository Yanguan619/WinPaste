package main

import (
	"image"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/winpaste/ui/internal/rec"
)

// runRecSelfTest drives one recording through the real engine.
//
//	WINPASTE_REC_SELFTEST="x,y,w,h,seconds[,cancel|pause]"
//
// It exists for automated end-to-end checks: no overlay, no mouse movement and
// no key injection, just the same record_start/stop messages the control bar
// sends. The engine writes the clip and puts it on the clipboard as usual.
// "pause" pauses halfway for two seconds, so the saved clip should be about
// two seconds shorter than the requested duration.
func runRecSelfTest(spec string, r *rec.Manager) {
	parts := strings.Split(spec, ",")
	if len(parts) < 5 {
		log.Printf("rec selftest: bad spec %q", spec)
		return
	}
	nums := make([]int, 0, 4)
	for _, p := range parts[:4] {
		n, err := strconv.Atoi(strings.TrimSpace(p))
		if err != nil {
			log.Printf("rec selftest: bad number %q", p)
			return
		}
		nums = append(nums, n)
	}
	secs, err := strconv.Atoi(strings.TrimSpace(parts[4]))
	if err != nil || secs <= 0 {
		log.Printf("rec selftest: bad duration %q", parts[4])
		return
	}
	action := ""
	if len(parts) > 5 {
		action = strings.TrimSpace(parts[5])
	}
	cancel := action == "cancel"
	pause := action == "pause"

	// Give the IPC client a moment to send ready before the first message.
	time.Sleep(1500 * time.Millisecond)
	rect := image.Rect(nums[0], nums[1], nums[0]+nums[2], nums[1]+nums[3])
	log.Printf("rec selftest: start %v for %ds (action=%q)", rect, secs, action)
	mygo.RunOnMain(func() { r.Start(rect, 240, 240) })
	if pause {
		time.Sleep(time.Duration(secs) * time.Second / 2)
		log.Printf("rec selftest: pause")
		mygo.RunOnMain(r.TogglePause)
		time.Sleep(2 * time.Second)
		log.Printf("rec selftest: resume")
		mygo.RunOnMain(r.TogglePause)
		time.Sleep(time.Duration(secs)*time.Second - time.Duration(secs)*time.Second/2)
	} else {
		time.Sleep(time.Duration(secs) * time.Second)
	}
	log.Printf("rec selftest: stop")
	mygo.RunOnMain(func() { r.Stop(cancel) })
}
