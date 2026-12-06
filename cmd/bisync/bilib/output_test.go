package bilib

import (
	"context"
	"log/slog"
	"sync"
	"testing"

	"github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/fs/log"
	"github.com/stretchr/testify/assert"
)

func TestTeeOutputConcurrent(t *testing.T) {
	// fs.Infof is filtered by the config log level before the handler
	ci := fs.GetConfig(context.Background())
	oldCI := ci.LogLevel
	ci.LogLevel = fs.LogLevelInfo
	defer func() { ci.LogLevel = oldCI }()
	old := log.Handler.SetLevel(slog.LevelWarn)
	defer log.Handler.SetLevel(old)

	start, done := make(chan struct{}), make(chan struct{})
	var outA, outB []byte
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		outA = TeeOutput(func() {
			fs.Infof(nil, "from A")
			close(start)
			<-done // B starts and finishes while A is still running
			fs.Infof(nil, "A after B")
		})
	}()
	go func() {
		defer wg.Done()
		<-start
		outB = TeeOutput(func() { fs.Infof(nil, "from B") })
		close(done)
	}()
	wg.Wait()
	assert.Contains(t, string(outA), "from A")
	assert.Contains(t, string(outA), "A after B", "A must keep capturing after B finishes")
	assert.Contains(t, string(outB), "from B")
	assert.Equal(t, slog.LevelWarn, log.Handler.SetLevel(slog.LevelWarn), "log level restored after both finish")
}
