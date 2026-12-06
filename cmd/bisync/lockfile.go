package bisync

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/rclone/rclone/cmd/bisync/bilib"
	"github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/lib/terminal"
)

const basicallyforever = fs.Duration(200 * 365 * 24 * time.Hour)

type lockFileOpt struct {
	stopRenewal func()
	data        struct {
		Session     string
		PID         string
		Host        string `json:",omitempty"`
		TimeRenewed time.Time
		TimeExpires time.Time
	}
}

func (b *bisyncRun) setLockFile() (err error) {
	b.lockFile = ""
	b.setLockFileExpiration()
	if !b.opt.DryRun {
		b.lockFile = b.basePath + ".lck"
		if bilib.FileExists(b.lockFile) {
			if !b.lockFileIsExpired() {
				return b.priorLockError()
			}
			if err = os.Remove(b.lockFile); err != nil && !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf(Color(terminal.RedFg, "cannot remove expired lock file: %s: %w"), b.lockFile, err)
			}
		}

		if err = b.createLockFile(); err != nil {
			if errors.Is(err, os.ErrExist) {
				return b.priorLockError()
			}
			return fmt.Errorf(Color(terminal.RedFg, "cannot create lock file: %s: %w"), b.lockFile, err)
		}
		fs.Debugf(nil, "Lock file created: %s", b.lockFile)
		if b.opt.MaxLock < basicallyforever {
			fs.Infof(nil, Color(terminal.HiBlueFg, "lock file set for %v. Expiration: %v"), b.opt.MaxLock, b.lockFileOpt.data.TimeExpires)
		}
		b.lockFileOpt.stopRenewal = b.startLockRenewal()
	}
	return nil
}

func (b *bisyncRun) priorLockError() error {
	errTip := Color(terminal.MagentaFg, "Tip: this indicates that another bisync run (of these same paths) either is still running or was interrupted before completion. \n")
	errTip += Color(terminal.MagentaFg, "If you're SURE you want to override this safety feature, you can delete the lock file with the following command, then run bisync again: \n")
	errTip += fmt.Sprintf(Color(terminal.HiRedFg, "rclone deletefile \"%s\""), b.lockFile)
	return fmt.Errorf(Color(terminal.RedFg, "prior lock file found: %s \n")+errTip, Color(terminal.HiYellowFg, b.lockFile))
}

// setLockData fills in the lock file contents for this run.
func (b *bisyncRun) setLockData() {
	b.lockFileOpt.data.Session = b.basePath
	b.lockFileOpt.data.PID = strconv.Itoa(os.Getpid())
	b.lockFileOpt.data.Host, _ = os.Hostname()
	b.lockFileOpt.data.TimeRenewed = time.Now()
	b.lockFileOpt.data.TimeExpires = time.Now().Add(time.Duration(b.opt.MaxLock))
}

// writeLockTemp writes the lock data to a new temporary file next to the
// lock file and returns its name.
func (b *bisyncRun) writeLockTemp() (string, error) {
	f, err := os.CreateTemp(filepath.Dir(b.lockFile), filepath.Base(b.lockFile)+".tmp-*")
	if err != nil {
		return "", err
	}
	err = json.NewEncoder(f).Encode(b.lockFileOpt.data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(f.Name(), bilib.PermSecure)
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return "", err
	}
	return f.Name(), nil
}

// createLockFile creates the lock file exclusively with its full JSON
// contents, so other runs never see a missing or partial lock. It
// returns an error wrapping os.ErrExist if the lock file already exists.
func (b *bisyncRun) createLockFile() error {
	b.setLockData()
	tmp, err := b.writeLockTemp()
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp) }()
	// a hard link is atomic and fails if the target exists
	err = os.Link(tmp, b.lockFile)
	if err == nil || errors.Is(err, os.ErrExist) {
		return err
	}
	f, err := os.OpenFile(b.lockFile, os.O_WRONLY|os.O_CREATE|os.O_EXCL, bilib.PermSecure)
	if err != nil {
		return err
	}
	err = json.NewEncoder(f).Encode(b.lockFileOpt.data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(b.lockFile)
	}
	return err
}

func (b *bisyncRun) removeLockFile() (err error) {
	if b.lockFile != "" {
		b.lockFileOpt.stopRenewal()
		err = os.Remove(b.lockFile)
		if err == nil {
			fs.Debugf(nil, "Lock file removed: %s", b.lockFile)
		} else {
			fs.Errorf(nil, "cannot remove lockfile %s: %v", b.lockFile, err)
		}
		b.lockFile = "" // block removing it again
	}
	return err
}

func (b *bisyncRun) setLockFileExpiration() {
	if b.opt.MaxLock > 0 && b.opt.MaxLock < fs.Duration(2*time.Minute) {
		fs.Logf(nil, Color(terminal.YellowFg, "--max-lock cannot be shorter than 2 minutes (unless 0.) Changing --max-lock from %v to %v"), b.opt.MaxLock, 2*time.Minute)
		b.opt.MaxLock = fs.Duration(2 * time.Minute)
	} else if b.opt.MaxLock <= 0 {
		b.opt.MaxLock = basicallyforever
	}
}

func (b *bisyncRun) renewLockFile() {
	if b.lockFile != "" && bilib.FileExists(b.lockFile) {
		b.setLockData()
		tmp, err := b.writeLockTemp()
		b.handleErr(b.lockFile, "error renewing lock file", err, true, true)
		if err == nil {
			err = os.Rename(tmp, b.lockFile)
			if err != nil {
				_ = os.Remove(tmp)
			}
			b.handleErr(b.lockFile, "error replacing lock file", err, true, true)
		}
		if b.opt.MaxLock < basicallyforever {
			fs.Infof(nil, Color(terminal.HiBlueFg, "lock file renewed for %v. New expiration: %v"), b.opt.MaxLock, b.lockFileOpt.data.TimeExpires)
		}
	}
}

func (b *bisyncRun) lockFileIsExpired() bool {
	if b.lockFile != "" && bilib.FileExists(b.lockFile) {
		rdf, err := os.Open(b.lockFile)
		b.handleErr(b.lockFile, "error reading lock file", err, true, true)
		dec := json.NewDecoder(rdf)
		var decodeErr error
		for {
			if err := dec.Decode(&b.lockFileOpt.data); err != nil {
				if err != io.EOF {
					decodeErr = err
				}
				break
			}
		}
		b.handleErr(b.lockFile, "error closing file", rdf.Close(), true, true)
		if decodeErr == nil && b.lockFileOpt.data.TimeExpires.IsZero() {
			decodeErr = errors.New("lock file is empty or has no expiry time")
		}
		if decodeErr != nil {
			if b.opt.MaxLock < basicallyforever {
				fs.Infof(b.lockFile, Color(terminal.YellowFg, "Lock file is unreadable (decode error: %v) and --max-lock is set. Treating as expired."), decodeErr)
				markFailed(b.listing1)
				markFailed(b.listing2)
				return true
			}
			fs.Errorf(b.lockFile, Color(terminal.RedFg, "Lock file exists, but contents are unreadable. (decode error: %v)"), decodeErr)
			return false
		}
		if b.lockOwnerGone() {
			fs.Infof(b.lockFile, Color(terminal.GreenFg, "Lock file found, but its bisync process (PID %s on this host) is no longer running. Will delete it and proceed."), b.lockFileOpt.data.PID)
			markFailed(b.listing1) // the run was interrupted, so the listing is untrusted
			markFailed(b.listing2)
			return true
		}
		if !b.lockFileOpt.data.TimeExpires.IsZero() && b.lockFileOpt.data.TimeExpires.Before(time.Now()) {
			fs.Infof(b.lockFile, Color(terminal.GreenFg, "Lock file found, but it expired at %v. Will delete it and proceed."), b.lockFileOpt.data.TimeExpires)
			markFailed(b.listing1) // listing is untrusted so force revert to prior (if --recover) or create new ones (if --resync)
			markFailed(b.listing2)
			return true
		}
		fs.Infof(b.lockFile, Color(terminal.RedFg, "Valid lock file found. Expires at %v. (%v from now)"), b.lockFileOpt.data.TimeExpires, time.Since(b.lockFileOpt.data.TimeExpires).Abs().Round(time.Second))
		prettyprint(b.lockFileOpt.data, "Lockfile info", fs.LogLevelInfo)
	}
	return false
}

// lockOwnerGone reports whether the lock file was written by a process
// on this host which is no longer running.
func (b *bisyncRun) lockOwnerGone() bool {
	d := b.lockFileOpt.data
	host, err := os.Hostname()
	if d.Host == "" || err != nil || d.Host != host {
		return false // older lock file or another machine: can't tell
	}
	pid, err := strconv.Atoi(d.PID)
	if err != nil || pid <= 0 {
		return false
	}
	return !processRunning(pid)
}

// StartLockRenewal renews the lockfile every --max-lock minus one minute.
//
// It returns a func which should be called to stop the renewal.
func (b *bisyncRun) startLockRenewal() func() {
	if b.opt.MaxLock <= 0 || b.opt.MaxLock >= basicallyforever || b.lockFile == "" {
		return func() {}
	}
	stopLockRenewal := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		ticker := time.NewTicker(time.Duration(b.opt.MaxLock) - time.Minute)
		for {
			select {
			case <-ticker.C:
				b.renewLockFile()
			case <-stopLockRenewal:
				ticker.Stop()
				return
			}
		}
	})
	return func() {
		close(stopLockRenewal)
		wg.Wait()
	}
}

func markFailed(file string) {
	failFile := file + "-err"
	if bilib.FileExists(file) {
		_ = os.Remove(failFile)
		_ = os.Rename(file, failFile)
	}
}
