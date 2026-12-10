// Command cfw unlocks the clock over USB burn mode, backs up its flash and
// installs clockd over adb.
//
// The unlock is inspired by luna-unlock (https://github.com/pullasuti/luna-unlock).
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"time"
)

var errUsage = errors.New("usage")

func main() {
	wait := flag.Duration("wait", 5*time.Minute, "how long to wait for the clock to enter burn mode")
	flag.StringVar(&releaseURL, "release", releaseURL, "the release to install from: its download address, or a folder with its files")
	flag.Usage = usage
	flag.Parse()

	command := flag.Arg(0)
	overUSB := command == "status" || command == "unlock" || command == "lock" || command == "dump"
	if !overUSB {
		stopAtNextADBCall()
	}
	err := run(command, flag.Args()[min(1, flag.NArg()):], *wait)
	switch {
	case err == nil:
		return
	case errors.Is(err, errUsage):
		usage()
		os.Exit(2)
	case errors.As(err, new(argError)):
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	case overUSB:
		logf("FAIL: %v", err)
	default:
		fmt.Fprintln(os.Stderr, err)
	}
	os.Exit(1)
}

func run(command string, args []string, wait time.Duration) error {
	switch command {
	case "status":
		return status(wait)
	case "unlock":
		return setFactoryMode(0, wait)
	case "lock":
		return setFactoryMode(1, wait)
	case "dump":
		return dump(wait, args)
	case "backup":
		if len(args) > 1 {
			return errUsage
		}
		return backup(append(args, "")[0])
	case "wifi":
		if len(args) != 3 {
			return errUsage
		}
		return wifi(args[0], args[1], args[2])
	case "install":
		if len(args) > 1 {
			return errUsage
		}
		return install(args)
	case "wakeword":
		if len(args) > 1 {
			return errUsage
		}
		return wakeword(args)
	case "uninstall":
		switch {
		case len(args) == 0:
			return uninstall(false)
		case len(args) == 1 && args[0] == "-all":
			return uninstall(true)
		}
		return errUsage
	case "push":
		return push(args)
	}
	return errUsage
}

func usage() {
	fmt.Fprintf(os.Stderr, `cfw %s
usage: cfw [-wait 5m] [-release <address or folder>] <command>

Over USB burn mode (start the command, then unplug and replug the clock's power):
  status                               show factory_mode, then leave the clock parked in U-Boot
  unlock                               set factory_mode=0 (root over adb) and reboot
  lock                                 set factory_mode=1 (stock) and reboot
  dump <addr> <len> <file>             save a RAM range, e.g. dump 0x1ec9e000 0x2500 env.bin

Over adb, on an unlocked clock:
  backup [dir]                         copy every flash partition, by default to dumps/flash-<date>
  wifi <network> <password> <country>  join a Wi-Fi network; the country is a code such as NL
  install [wake word archive]          install clockd to start at boot, and the wake word helper
  wakeword [wake word archive]         install only the wake word helper and its models
  uninstall [-all]                     undo install; -all also removes /data/cfw with the settings
  push [clockd arguments]              copy clockd to /data/cfw and restart it, e.g. push -debug

Run from the repository, install and push build clockd from source. A cfw
from the release page downloads clockd and the wake word archive from its
release. A wake word archive is a file or a download address.
`, version)
}
