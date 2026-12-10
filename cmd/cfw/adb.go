package main

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"sync/atomic"
)

var (
	interrupted                   atomic.Bool
	errInterrupted                = errors.New("interrupted")
	interruptCtx, cancelDownloads = context.WithCancel(context.Background())
)

// Ctrl-C also stops the adb call or download that is running. The command
// then stops at its next adb call, so that its deferred cleanup on the clock
// still runs. A second Ctrl-C quits at once.
func stopAtNextADBCall() {
	c := make(chan os.Signal, 1)
	signal.Notify(c, os.Interrupt)
	go func() {
		for range c {
			if interrupted.Swap(true) {
				os.Exit(130)
			}
			cancelDownloads()
		}
	}()
}

func cleanUp(command string) {
	cmd := exec.Command("adb", "shell", command)
	cmd.Stderr = os.Stderr
	cmd.Run()
}

func clock(command string) (string, error) {
	if interrupted.Load() {
		return "", errInterrupted
	}
	cmd := exec.Command("adb", "shell", command)
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("adb shell: %w", err)
	}
	return strings.ReplaceAll(string(out), "\r", ""), nil
}

func clockPrint(command string) error {
	out, err := clock(command)
	fmt.Print(out)
	return err
}

func clockYes(command string) (bool, error) {
	out, err := clock(command + " && echo yes")
	return strings.Contains(out, "yes"), err
}

func adb(args ...string) error {
	if interrupted.Load() {
		return errInterrupted
	}
	cmd := exec.Command("adb", args...)
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("adb %s: %w", args[0], err)
	}
	return nil
}

func remoteMD5(path string) (string, error) {
	out, err := clock("md5sum " + path + ` | cut -d" " -f1`)
	return strings.TrimSpace(out), err
}

func localMD5(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := md5.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func sameRemoteMD5(a, b string) (bool, error) {
	ma, err := remoteMD5(a)
	if err != nil {
		return false, err
	}
	mb, err := remoteMD5(b)
	return err == nil && ma != "" && ma == mb, err
}

func refuseOverNetwork() error {
	serial, _ := exec.Command("adb", "get-serialno").Output()
	if !strings.Contains(string(serial), ":") {
		return nil
	}
	on, _ := clockYes(`grep -Eq "\"developer_access\":[[:space:]]*true" /data/cfw/settings.json 2>/dev/null`)
	if on {
		return nil
	}
	return errors.New("adb is connected over the network and developer access is off on the clock, so this build would close adb over the network: use USB, or switch developer access on in the web UI (Settings) first")
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
