package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func chdirRepo() error {
	dir, err := os.Getwd()
	if err != nil {
		return err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "cmd", "clockd")); err == nil {
			return os.Chdir(dir)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return errors.New("run this inside the repository (cmd/clockd not found), or give a release with -release")
		}
		dir = parent
	}
}

type clockdFiles struct{ clockd, start, dnsmasq string }

// getClockd builds clockd in the repository, or, for a cfw with a release
// address, downloads it and the two /system files of the start script and
// the setup hotspot from that release into dir.
func getClockd(dir string) (clockdFiles, error) {
	if releaseURL == "" {
		return clockdFiles{"build/clockd", "scripts/clockd_start.sh", "scripts/dnsmasq.conf"}, buildClockd()
	}
	var f clockdFiles
	for _, p := range []struct {
		name string
		path *string
	}{{"clockd", &f.clockd}, {"clockd_start.sh", &f.start}, {"dnsmasq.conf", &f.dnsmasq}} {
		var err error
		if *p.path, err = releaseFile(p.name, dir); err != nil {
			return f, err
		}
	}
	return f, nil
}

func buildClockd() error {
	if err := chdirRepo(); err != nil {
		return err
	}
	if err := os.MkdirAll("build", 0o755); err != nil {
		return err
	}
	cmd := exec.Command("go", "build", "-trimpath",
		"-ldflags=-s -w -X main.buildDate="+time.Now().UTC().Format("2006-01-02"), "-o", "build/clockd", "./cmd/clockd")
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH=arm", "GOARM=7")
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("building clockd: %w", err)
	}
	return nil
}

func dfAvailable(df string) (int64, error) {
	lines := strings.Split(df, "\n")
	if len(lines) >= 2 {
		if fields := strings.Fields(lines[1]); len(fields) >= 4 {
			return strconv.ParseInt(fields[3], 10, 64)
		}
	}
	return 0, fmt.Errorf("cannot read the free space from df: %q", df)
}

func keepOriginal(path, isOurs, ours string) error {
	if exists, err := clockYes("test -f " + path + ".orig"); err != nil || exists {
		if exists {
			fmt.Printf("%s.orig exists, keeping it\n", path)
		}
		return err
	}
	if replaced, err := clockYes(isOurs); err != nil || replaced {
		if replaced {
			return fmt.Errorf("%s is already %s, but %s.orig is missing", path, ours, filepath.Base(path))
		}
		return err
	}
	if err := clockPrint("cp -p " + path + " " + path + ".orig.new"); err != nil {
		return err
	}
	if same, err := sameRemoteMD5(path, path+".orig.new"); err != nil || !same {
		if err == nil {
			err = fmt.Errorf("the copy %s.orig differs from %s", path, path)
		}
		return err
	}
	if err := clockPrint("mv " + path + ".orig.new " + path + ".orig"); err != nil {
		return err
	}
	fmt.Printf("kept the original as %s.orig\n", path)
	return nil
}

func install(args []string) error {
	if err := refuseOverNetwork(); err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "cfw-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	wake, err := wakewordArchive(append(args, "")[0], dir)
	if err != nil {
		return err
	}
	files, err := getClockd(dir)
	if err != nil {
		return err
	}
	info, err := os.Stat(files.clockd)
	if err != nil {
		return err
	}
	needKB := info.Size()/1024 + 4096
	df, err := clock("df /system")
	if err != nil {
		return err
	}
	freeKB, err := dfAvailable(df)
	if err != nil {
		return err
	}
	if freeKB < needKB {
		return fmt.Errorf("/system has %d KB free, %d KB are needed", freeKB, needKB)
	}

	defer cleanUp("rm -f /system/bin/ota.orig.new /system/etc/dnsmasq.conf.orig.new /system/bin/ota.new /system/bin/clockd.new /system/etc/dnsmasq.conf.new /data/cfw/clockd.new")
	if err := keepOriginal("/system/bin/ota", "grep -q clockd /system/bin/ota", "the start script"); err != nil {
		return err
	}
	if err := keepOriginal("/system/etc/dnsmasq.conf", `grep -q "^address=" /system/etc/dnsmasq.conf`, "the captive portal configuration"); err != nil {
		return err
	}

	if err := clockPrint("mkdir -p /data/cfw"); err != nil {
		return err
	}
	for _, p := range [][2]string{
		{files.clockd, "/data/cfw/clockd.new"},
		{files.start, "/system/bin/ota.new"},
		{files.dnsmasq, "/system/etc/dnsmasq.conf.new"},
	} {
		if err := adb("push", p[0], p[1]); err != nil {
			return err
		}
	}
	if err := clockPrint(`chmod 755 /data/cfw/clockd.new /system/bin/ota.new
    chmod 644 /system/etc/dnsmasq.conf.new
    cp /data/cfw/clockd.new /system/bin/clockd.new && chmod 755 /system/bin/clockd.new`); err != nil {
		return err
	}
	remote, err := remoteMD5("/system/bin/clockd.new")
	if err != nil {
		return err
	}
	local, err := localMD5(files.clockd)
	if err != nil {
		return err
	}
	if remote != local {
		return fmt.Errorf("the copy /system/bin/clockd.new differs from %s", files.clockd)
	}
	if err := clockPrint(`sync
    mv /system/bin/clockd.new /system/bin/clockd
    mv /data/cfw/clockd.new /data/cfw/clockd
    mv /system/bin/ota.new /system/bin/ota
    mv /system/etc/dnsmasq.conf.new /system/etc/dnsmasq.conf
    sync
    killall clockd 2>/dev/null
    for i in 1 2 3 4 5 6 7 8 9 10; do pidof clockd >/dev/null || break; sleep 1; done`); err != nil {
		return err
	}
	if err := restartDetached("stop ota_service; start ota_service"); err != nil {
		return err
	}
	if err := clockPrint("df /system"); err != nil {
		return err
	}
	if err := checkRunning(); err != nil {
		return err
	}
	if wake == "" {
		fmt.Println("the wake word helper was not installed: give its archive, cfw install " + wakewordName + ", or install it later with cfw wakeword or on the Update page")
		return nil
	}
	if err := installWakeword(wake); err != nil {
		return fmt.Errorf("clockd is installed, but the wake word helper is not: %w", err)
	}
	return nil
}

func wakeword(args []string) error {
	dir, err := os.MkdirTemp("", "cfw-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	wake, err := wakewordArchive(append(args, "")[0], dir)
	if err != nil {
		return err
	}
	if wake == "" {
		return argError("give the wake word archive: cfw wakeword " + wakewordName + " (a file, or its address on the project's release page)")
	}
	return installWakeword(wake)
}

// uninstall puts the stock ota and dnsmasq.conf back and removes clockd from
// /system and /data. With all, it removes /data/cfw as a whole: settings,
// logins, the Home Assistant key, the log, the wake word helper and models.
func uninstall(all bool) error {
	if orig, err := clockYes("test -f /system/bin/ota.orig"); err != nil || !orig {
		if err == nil {
			err = errors.New("/system/bin/ota.orig is missing, nothing to undo")
		}
		return err
	}
	dnsmasq, err := clockYes("test -f /system/etc/dnsmasq.conf.orig")
	if err != nil {
		return err
	}
	if !dnsmasq {
		if replaced, err := clockYes(`grep -q "^address=" /system/etc/dnsmasq.conf`); err != nil || replaced {
			if err == nil {
				err = errors.New("/system/etc/dnsmasq.conf is the captive portal configuration, but dnsmasq.conf.orig is missing, nothing changed")
			}
			return err
		}
	}
	defer cleanUp("rm -f /system/bin/ota.new /system/etc/dnsmasq.conf.new")
	if err := copyOnClock("/system/bin/ota.orig", "/system/bin/ota.new"); err != nil {
		return err
	}
	removeData := "rm -f /data/cfw/clockd /data/cfw/clockd.new /data/cfw/clockd.prev /data/cfw/clockd.failed /data/cfw/clockd.upload /data/cfw/clockd.upload.part"
	if all {
		removeData = "rm -rf /data/cfw"
	}
	restoreDnsmasq := "true"
	if dnsmasq {
		if err := copyOnClock("/system/etc/dnsmasq.conf.orig", "/system/etc/dnsmasq.conf.new"); err != nil {
			return err
		}
		restoreDnsmasq = "mv /system/etc/dnsmasq.conf.new /system/etc/dnsmasq.conf && rm /system/etc/dnsmasq.conf.orig"
	}
	if err := clockPrint(`killall clockd 2>/dev/null
    for i in 1 2 3 4 5 6 7 8 9 10; do pidof clockd >/dev/null || break; sleep 1; done
    stop ota_service
    sync
    mv /system/bin/ota.new /system/bin/ota
    ` + restoreDnsmasq + `
    rm -f /system/bin/clockd /system/bin/clockd.new /system/bin/ota.orig.new /system/etc/dnsmasq.conf.orig.new
    ` + removeData + `
    sync
    rm /system/bin/ota.orig
    sync
    start ota_service
    md5sum /system/bin/ota
    df /system`); err != nil {
		return err
	}
	if all {
		fmt.Println("the stock ota is back and /data/cfw is gone; reboot the clock to start the other stock services again")
	} else {
		fmt.Println("the stock ota is back; the settings and the wake word helper stay in /data/cfw (cfw uninstall -all removes them); reboot the clock to start the other stock services again")
	}
	return nil
}

func copyOnClock(from, to string) error {
	if err := clockPrint("cp -p " + from + " " + to); err != nil {
		return err
	}
	same, err := sameRemoteMD5(to, from)
	if err == nil && !same {
		err = fmt.Errorf("the copy of %s differs, nothing changed", filepath.Base(from))
	}
	return err
}

func push(args []string) error {
	if err := refuseOverNetwork(); err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "cfw-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	files, err := getClockd(dir)
	if err != nil {
		return err
	}
	if err := clockPrint("mkdir -p /data/cfw"); err != nil {
		return err
	}
	if err := adb("push", files.clockd, "/data/cfw/clockd.new"); err != nil {
		return err
	}
	if err := clockPrint(`chmod 755 /data/cfw/clockd.new && mv /data/cfw/clockd.new /data/cfw/clockd
    if pidof clockd >/dev/null; then
        killall clockd
        for i in 1 2 3 4 5 6 7 8 9 10; do pidof clockd >/dev/null || break; sleep 1; done
    fi`); err != nil {
		return err
	}
	if err := restartDetached(`if grep -q clockd /system/bin/ota; then stop ota_service; fi
    killall -9 clockd 2>/dev/null
    sleep 1
    cd /data/cfw && setsid nohup ./clockd` + quoteArgs(args) + ` >>clockd.log 2>&1 </dev/null &
    sleep 2
    if grep -q clockd /system/bin/ota; then start ota_service; fi`); err != nil {
		return err
	}
	return checkRunning()
}

func quoteArgs(args []string) string {
	var b strings.Builder
	for _, a := range args {
		b.WriteString(" " + shellQuote(a))
	}
	return b.String()
}

var restartWait = 6 * time.Second

// The new clockd restarts adbd when developer access is off, which ends this
// adb session, so the restart runs detached on the clock.
func restartDetached(script string) error {
	if err := clockPrint("setsid nohup sh -c " + shellQuote(script) + " >/dev/null 2>&1 </dev/null & sleep 1"); err != nil {
		return err
	}
	time.Sleep(restartWait)
	return adb("wait-for-device")
}

func checkRunning() error {
	out, err := clock(`pidof clockd >/dev/null && echo "clockd running, pid $(pidof clockd)" || tail -n 20 /data/cfw/clockd.log`)
	if err != nil {
		return err
	}
	fmt.Print(out)
	if !strings.HasPrefix(out, "clockd running") {
		return errors.New("clockd is not running")
	}
	return nil
}
