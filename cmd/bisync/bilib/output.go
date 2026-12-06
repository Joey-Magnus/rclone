// Package bilib provides common stuff for bisync and bisync_test
package bilib

import (
	"bytes"
	"log/slog"
	"sync"

	"github.com/rclone/rclone/fs/log"
)

// CaptureOutput runs a function capturing its output at log level INFO.
func CaptureOutput(fun func()) []byte {
	var mu sync.Mutex
	buf := &bytes.Buffer{}
	oldLevel := log.Handler.SetLevel(slog.LevelInfo)
	log.Handler.SetOutput(func(level slog.Level, text string) {
		mu.Lock()
		defer mu.Unlock()
		buf.WriteString(text)
	})
	defer func() {
		log.Handler.ResetOutput()
		log.Handler.SetLevel(oldLevel)
	}()
	fun()
	mu.Lock()
	defer mu.Unlock()
	return buf.Bytes()
}

var (
	teeMu       sync.Mutex
	teeCount    int
	teeOldLevel slog.Level
)

// TeeOutput runs a function and returns a copy of the log output
// produced while it ran, at log level INFO or more verbose.
//
// Unlike CaptureOutput the log output still goes to its usual
// destination as it happens, and several TeeOutput calls may run at
// once (e.g. concurrent rc jobs). The output includes everything logged
// by the process during the call.
func TeeOutput(fun func()) []byte {
	var mu sync.Mutex
	buf := &bytes.Buffer{}

	teeMu.Lock()
	if teeCount == 0 {
		teeOldLevel = log.Handler.SetLevel(slog.LevelInfo)
		if teeOldLevel < slog.LevelInfo {
			log.Handler.SetLevel(teeOldLevel) // already more verbose
		}
	}
	teeCount++
	teeMu.Unlock()

	remove := log.Handler.AddOutputRemovable(false, func(level slog.Level, text string) {
		mu.Lock()
		defer mu.Unlock()
		buf.WriteString(text)
	})
	defer func() {
		remove()
		teeMu.Lock()
		teeCount--
		if teeCount == 0 {
			log.Handler.SetLevel(teeOldLevel)
		}
		teeMu.Unlock()
	}()
	fun()
	mu.Lock()
	defer mu.Unlock()
	return bytes.Clone(buf.Bytes())
}
