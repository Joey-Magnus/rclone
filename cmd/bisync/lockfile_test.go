package bisync

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/rclone/rclone/fs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newTestLockfileBisyncRun(t *testing.T, lockContent string, maxLock fs.Duration) *bisyncRun {
	t.Helper()
	dir := t.TempDir()
	lockPath := filepath.Join(dir, "test.lck")
	require.NoError(t, os.WriteFile(lockPath, []byte(lockContent), 0600))

	listing1 := filepath.Join(dir, "listing1")
	listing2 := filepath.Join(dir, "listing2")
	require.NoError(t, os.WriteFile(listing1, []byte(""), 0600))
	require.NoError(t, os.WriteFile(listing2, []byte(""), 0600))

	return &bisyncRun{
		lockFile: lockPath,
		opt:      &Options{MaxLock: maxLock},
		listing1: listing1,
		listing2: listing2,
	}
}

func TestLockfileIsExpired_UnreadableWithMaxLock(t *testing.T) {
	b := newTestLockfileBisyncRun(t, "not json!!!", fs.Duration(5*time.Minute))
	assert.True(t, b.lockFileIsExpired(), "unreadable lockfile with --max-lock set should be treated as expired")
}

func TestLockfileIsExpired_UnreadableWithoutMaxLock(t *testing.T) {
	b := newTestLockfileBisyncRun(t, "not json!!!", basicallyforever)
	assert.False(t, b.lockFileIsExpired(), "unreadable lockfile without --max-lock should not be treated as expired")
}

func TestLockfileIsExpired_EmptyWithMaxLock(t *testing.T) {
	b := newTestLockfileBisyncRun(t, "", fs.Duration(5*time.Minute))
	assert.True(t, b.lockFileIsExpired(), "empty lockfile with --max-lock set should be treated as expired")
}

func TestLockfileIsExpired_EmptyWithoutMaxLock(t *testing.T) {
	b := newTestLockfileBisyncRun(t, "", basicallyforever)
	assert.False(t, b.lockFileIsExpired(), "empty lockfile without --max-lock should not be treated as expired")
}

func TestLockfileIsExpired_ValidExpired(t *testing.T) {
	data := struct {
		Session     string
		PID         string
		TimeRenewed time.Time
		TimeExpires time.Time
	}{
		Session:     "test",
		PID:         "12345",
		TimeRenewed: time.Now().Add(-10 * time.Minute),
		TimeExpires: time.Now().Add(-5 * time.Minute),
	}
	content, err := json.Marshal(data)
	require.NoError(t, err)

	b := newTestLockfileBisyncRun(t, string(content), fs.Duration(5*time.Minute))
	assert.True(t, b.lockFileIsExpired(), "valid lockfile with past expiry should be expired")
}

func TestLockfileIsExpired_ValidNotExpired(t *testing.T) {
	data := struct {
		Session     string
		PID         string
		TimeRenewed time.Time
		TimeExpires time.Time
	}{
		Session:     "test",
		PID:         "12345",
		TimeRenewed: time.Now(),
		TimeExpires: time.Now().Add(10 * time.Minute),
	}
	content, err := json.Marshal(data)
	require.NoError(t, err)

	b := newTestLockfileBisyncRun(t, string(content), fs.Duration(5*time.Minute))
	assert.False(t, b.lockFileIsExpired(), "valid lockfile with future expiry should not be expired")
}

func lockJSON(t *testing.T, pid int, host string, expires time.Time) string {
	t.Helper()
	data := map[string]any{"Session": "test", "PID": strconv.Itoa(pid), "Host": host,
		"TimeRenewed": time.Now(), "TimeExpires": expires}
	content, err := json.Marshal(data)
	require.NoError(t, err)
	return string(content)
}

func TestLockfileIsExpired_OwnerGone(t *testing.T) {
	host, err := os.Hostname()
	require.NoError(t, err)
	// a PID which can't be running
	b := newTestLockfileBisyncRun(t, lockJSON(t, 1<<30, host, time.Now().Add(time.Hour)), basicallyforever)
	assert.True(t, b.lockFileIsExpired(), "lock whose process is gone should be treated as expired")
	assert.FileExists(t, b.listing1+"-err", "listings should be marked failed")
}

func TestLockfileIsExpired_OwnerAlive(t *testing.T) {
	host, err := os.Hostname()
	require.NoError(t, err)
	b := newTestLockfileBisyncRun(t, lockJSON(t, os.Getpid(), host, time.Now().Add(time.Hour)), basicallyforever)
	assert.False(t, b.lockFileIsExpired(), "lock held by a running process must stay valid")
}

func TestLockfileIsExpired_OtherHost(t *testing.T) {
	b := newTestLockfileBisyncRun(t, lockJSON(t, 1<<30, "some-other-host.invalid", time.Now().Add(time.Hour)), basicallyforever)
	assert.False(t, b.lockFileIsExpired(), "can't judge a PID from another host")
}

func TestCreateLockFile(t *testing.T) {
	dir := t.TempDir()
	b := &bisyncRun{lockFile: filepath.Join(dir, "x.lck"), opt: &Options{MaxLock: basicallyforever}, basePath: "base"}
	require.NoError(t, b.createLockFile())
	raw, err := os.ReadFile(b.lockFile)
	require.NoError(t, err)
	var got lockFileOpt
	require.NoError(t, json.Unmarshal(raw, &got.data), "lock file must hold complete JSON from the start")
	assert.Equal(t, strconv.Itoa(os.Getpid()), got.data.PID)
	assert.False(t, got.data.TimeExpires.IsZero())

	err = b.createLockFile()
	assert.ErrorIs(t, err, os.ErrExist, "second create must fail exclusively")
	entries, _ := os.ReadDir(dir)
	assert.Len(t, entries, 1, "no temp files left behind")
}
