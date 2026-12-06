package sweeper

import (
	"time"

	"avenue/backend/logger"
)

// runEvery runs fn once immediately and then on every interval in a new
// goroutine. A panic in fn is recovered and logged so a single bad sweep
// can't take the process down, and the loop keeps running.
func runEvery(name string, interval time.Duration, fn func()) {
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		runRecovered(name, fn)
		for range ticker.C {
			runRecovered(name, fn)
		}
	}()
}

func runRecovered(name string, fn func()) {
	defer func() {
		if r := recover(); r != nil {
			logger.Errorf("%s: recovered from panic: %v", name, r)
		}
	}()
	fn()
}
