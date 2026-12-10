package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestRunRejectsWrongArguments(t *testing.T) {
	for _, args := range [][]string{
		{},
		{"nonsense"},
		{"backup", "a", "b"},
		{"wifi", "net", "password"},
		{"wifi", "net", "password", "NL", "extra"},
		{"install", "a", "b"},
		{"wakeword", "a", "b"},
		{"uninstall", "-all", "-f"},
		{"uninstall", "-f"},
	} {
		if err := run(append(args, "")[0], args[min(1, len(args)):], 0); !errors.Is(err, errUsage) {
			t.Errorf("%q: got %v, want the usage", args, err)
		}
	}
	if err := run("dump", []string{"0x0"}, 0); err == nil || errors.Is(err, errUsage) {
		t.Errorf("dump with one argument: got %v", err)
	}
}

func TestParseMTD(t *testing.T) {
	got := parseMTD("dev:    size   erasesize  name\nmtd0: 00400000 00040000 \"bootloader\"\nmtd5: 0a000000 00040000 \"system_a\"\nmtd8: 07700000 00040000 \"user data\"\n")
	want := []partition{{"mtd0", 0x400000, "bootloader"}, {"mtd5", 0xa000000, "system_a"}, {"mtd8", 0x7700000, "user data"}}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestDfAvailable(t *testing.T) {
	free, err := dfAvailable("Filesystem      1K-blocks\tUsed  Available Use% Mounted on\n/dev/ubi5_0        135252     115844      19408  86% /system\n")
	if err != nil || free != 19408 {
		t.Errorf("got %d, %v", free, err)
	}
	for _, df := range []string{"", "df: /system: No such file or directory\n", "Filesystem 1K-blocks Used Available\n/dev/ubi5_0 135252\n"} {
		if _, err := dfAvailable(df); err == nil {
			t.Errorf("%q: no error", df)
		}
	}
}

func TestLocalMD5(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f")
	os.WriteFile(path, []byte("abc"), 0o644)
	if sum, err := localMD5(path); err != nil || sum != "900150983cd24fb0d6963f7d28e17f72" {
		t.Errorf("got %s, %v", sum, err)
	}
}

func TestWifiRefusesBadArgumentsBeforeAdb(t *testing.T) {
	log := fakeADB(t, "", "")
	for _, c := range [][3]string{
		{"n", "short", "NL"},
		{`a"b`, "long enough", "NL"},
		{"n", "long enough", "nl"},
	} {
		if err := wifi(c[0], c[1], c[2]); !errors.As(err, new(argError)) {
			t.Errorf("%q: got %v", c, err)
		}
	}
	if calls, _ := os.ReadFile(log); len(calls) != 0 {
		t.Errorf("adb calls:\n%s", calls)
	}
}

func TestWpaState(t *testing.T) {
	if s := wpaState("bssid=x\nwpa_state=COMPLETED\nip_address=y\n"); s != "wpa_state=COMPLETED" {
		t.Errorf("got %q", s)
	}
	if s := wpaState("FAIL\n"); s != "" {
		t.Errorf("got %q", s)
	}
}

func TestQuotingSurvivesTwoShells(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs sh")
	}
	args := []string{"-debug", "two words", `it's`, `$HOME "x" \n`, ""}
	out, err := exec.Command("sh", "-c", "sh -c "+shellQuote(`printf '[%s]\n'`+quoteArgs(args))).Output()
	if err != nil {
		t.Fatal(err)
	}
	var want string
	for _, a := range args {
		want += "[" + a + "]\n"
	}
	if string(out) != want {
		t.Errorf("got %q, want %q", out, want)
	}
}

func fakeADB(t *testing.T, serial, shellReply string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake adb is a shell script")
	}
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	script := `#!/bin/sh
echo "$*" >> ` + log + `
case "$1" in
get-serialno) echo '` + serial + `' ;;
shell) printf '%s' '` + shellReply + `' ;;
pull) exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "adb"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return log
}

func TestRefusesOverNetworkWithDeveloperAccessOff(t *testing.T) {
	for _, command := range []string{"push", "install"} {
		log := fakeADB(t, "192.0.2.1:5555", "")
		err := run(command, nil, 0)
		if err == nil || !strings.Contains(err.Error(), "developer access is off") {
			t.Fatalf("%s: got %v", command, err)
		}
		calls, _ := os.ReadFile(log)
		if strings.Contains(string(calls), "push") || strings.Count(string(calls), "\n") != 2 {
			t.Errorf("%s: adb calls after the refusal:\n%s", command, calls)
		}
	}
}

func TestDeveloperAccessCheck(t *testing.T) {
	for _, c := range []struct {
		serial, reply string
		refuse        bool
	}{
		{"192.0.2.1:5555", "yes\r\n", false},
		{"192.0.2.1:5555", "", true},
		{"0123456789ABCDEF", "", false},
	} {
		fakeADB(t, c.serial, c.reply)
		if err := refuseOverNetwork(); (err != nil) != c.refuse {
			t.Errorf("serial %s, reply %q: got %v", c.serial, c.reply, err)
		}
	}
}

func TestKeepOriginalRefusesWhenAlreadyReplaced(t *testing.T) {
	fakeADB(t, "", "yes\n")
	err := keepOriginal("/system/bin/ota", "grep -q clockd /system/bin/ota", "the start script")
	if err != nil {
		t.Fatalf("ota.orig exists: got %v", err)
	}
	dir := t.TempDir()
	script := `#!/bin/sh
case "$2" in
"test -f "*) ;;
*) echo yes ;;
esac
`
	os.WriteFile(filepath.Join(dir, "adb"), []byte(script), 0o755)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	err = keepOriginal("/system/bin/ota", "grep -q clockd /system/bin/ota", "the start script")
	if err == nil || err.Error() != "/system/bin/ota is already the start script, but ota.orig is missing" {
		t.Errorf("got %v", err)
	}
}

func TestBackupRemovesTheStagedCopyOnError(t *testing.T) {
	log := fakeADB(t, "", `mtd1: 00001000 00001000 "tpl"`)
	if err := backup(t.TempDir()); err == nil {
		t.Fatal("no error from a failed pull")
	}
	calls, _ := os.ReadFile(log)
	if !strings.HasSuffix(string(calls), "/mtd1-tpl.bin\nshell rm -f /dev/shm/mtd.bin\n") {
		t.Errorf("the staged copy was not removed:\n%s", calls)
	}
}

func TestInterruptStopsAdbCallsButNotTheCleanup(t *testing.T) {
	log := fakeADB(t, "", "")
	interrupted.Store(true)
	defer interrupted.Store(false)
	if err := uninstall(false); !errors.Is(err, errInterrupted) {
		t.Errorf("uninstall: got %v", err)
	}
	if err := adb("push", "a", "b"); !errors.Is(err, errInterrupted) {
		t.Errorf("adb: got %v", err)
	}
	cleanUp("rm -f /system/bin/ota.new")
	if calls, _ := os.ReadFile(log); string(calls) != "shell rm -f /system/bin/ota.new\n" {
		t.Errorf("adb calls:\n%s", calls)
	}
}

func TestUninstallCommands(t *testing.T) {
	for _, all := range []bool{false, true} {
		log := fakeADB(t, "", "yes\n")
		if err := uninstall(all); err != nil {
			t.Fatalf("all %t: %v", all, err)
		}
		calls, _ := os.ReadFile(log)
		for _, want := range []string{
			"cp -p /system/bin/ota.orig /system/bin/ota.new",
			"cp -p /system/etc/dnsmasq.conf.orig /system/etc/dnsmasq.conf.new",
			"mv /system/bin/ota.new /system/bin/ota\n",
			"rm /system/bin/ota.orig /system/bin/clockd\n",
			"mv /system/etc/dnsmasq.conf.new /system/etc/dnsmasq.conf && rm /system/etc/dnsmasq.conf.orig\n",
			map[bool]string{false: "rm -f /data/cfw/clockd ", true: "rm -rf /data/cfw\n"}[all],
		} {
			if !strings.Contains(string(calls), want) {
				t.Errorf("all %t: no %q in\n%s", all, want, calls)
			}
		}
		if !all && strings.Contains(string(calls), "rm -rf /data/cfw") {
			t.Errorf("uninstall without -all removes /data/cfw:\n%s", calls)
		}
	}
}
