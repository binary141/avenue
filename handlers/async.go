package handlers

import "avenue/backend/logger"

// goSafe runs fn in its own goroutine. Goroutines are not covered by gin's
// Recovery middleware, so a panic in one would take the whole process down;
// it is recovered and logged here instead.
func goSafe(name string, fn func()) {
	go func() {
		defer func() {
			if r := recover(); r != nil {
				logger.Errorf("panic in background task %s: %v", name, r)
			}
		}()
		fn()
	}()
}
