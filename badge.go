package main

import (
	"context"
	"time"

	"github.com/ewaldj/ewake/core"
)

// runBadge shows the number of online hosts on the Dock or taskbar icon.
// It runs in Go, not in the UI, so it also works while the window is minimized.
func runBadge(ctx context.Context, svc *core.Service) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for last, i := 0, 0; ; i++ {
		// repeated now and then, because a restart of the Explorer drops the number
		if n := core.Online(svc); n != last || i%10 == 0 {
			setBadge(n)
			last = n
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
