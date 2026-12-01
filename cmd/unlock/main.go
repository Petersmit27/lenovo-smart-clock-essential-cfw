// Command unlock switches the clock between locked (stock) and unlocked (root
// over adb) by setting U-Boot's factory_mode through USB burn mode.
//
// Inspired by luna-unlock (https://github.com/pullasuti/luna-unlock).
package main

import (
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

func main() {
	wait := flag.Duration("wait", 5*time.Minute, "how long to wait for the clock to enter burn mode")
	flag.Usage = usage
	flag.Parse()

	var err error
	switch flag.Arg(0) {
	case "status":
		err = status(*wait)
	case "unlock":
		err = setFactoryMode(0, *wait)
	case "lock":
		err = setFactoryMode(1, *wait)
	case "dump":
		err = dump(*wait, flag.Args()[1:])
	default:
		usage()
		os.Exit(2)
	}
	if err != nil {
		logf("FAIL: %v", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintf(os.Stderr, `usage: unlock [-wait 5m] <command>

  status                   show factory_mode, then leave the clock parked in U-Boot
  unlock                   set factory_mode=0 (root over adb) and reboot
  lock                     set factory_mode=1 (stock) and reboot
  dump <addr> <len> <file> save a RAM range, e.g. dump 0x1ec9e000 0x2500 env.bin

Start the command, then unplug and replug the clock's power.
`)
}

func logf(format string, args ...any) {
	fmt.Printf("[%s] %s\n", time.Now().Format("15:04:05"), fmt.Sprintf(format, args...))
}

func park(wait time.Duration) (*burnMode, error) {
	logf("waiting for burn mode: unplug and replug the clock's power, unless it is already parked")
	b, err := waitForBurnMode(wait)
	if err != nil {
		return nil, err
	}
	logf("clock parked in U-Boot")
	return b, nil
}

func status(wait time.Duration) error {
	b, err := park(wait)
	if err != nil {
		return err
	}
	defer b.Close()
	for _, v := range []int{0, 1} {
		if addr, ok := b.findInMemory([]byte(fmt.Sprintf("factory_mode=%d", v))); ok {
			logf("factory_mode=%d (environment copy at 0x%x)", v, addr)
			logf("the clock stays in U-Boot until its power is cycled")
			return nil
		}
	}
	return fmt.Errorf("factory_mode not found in U-Boot's environment in RAM")
}

func setFactoryMode(value int, wait time.Duration) error {
	b, err := park(wait)
	if err != nil {
		return err
	}
	defer b.Close()

	steps := []string{fmt.Sprintf("setenv factory_mode %d", value), "saveenv"}
	for _, cmd := range steps {
		reply, err := b.command(cmd, 1500*time.Millisecond)
		if err != nil {
			return fmt.Errorf("%s: %v (clock left in U-Boot, nothing reset)", cmd, err)
		}
		if !strings.Contains(reply, "success") {
			return fmt.Errorf("%s: U-Boot replied %q (clock left in U-Boot, nothing reset)", cmd, reply)
		}
		logf("%s: ok", cmd)
	}

	needle := []byte(fmt.Sprintf("factory_mode=%d", value))
	addr, ok := b.findInMemory(needle)
	if !ok {
		return fmt.Errorf("factory_mode=%d not found in U-Boot's environment in RAM (clock left in U-Boot, nothing reset)", value)
	}
	logf("factory_mode=%d confirmed in U-Boot's environment at 0x%x", value, addr)

	if err := b.send("reset"); err != nil {
		return fmt.Errorf("reset: %v (factory_mode is saved; cycle the power to reboot)", err)
	}
	if value == 0 {
		logf("rebooting unlocked: adb should answer as root once the clock has booted")
	} else {
		logf("rebooting locked: adb should be gone once the clock has booted")
	}
	return nil
}

func dump(wait time.Duration, args []string) error {
	if len(args) != 3 {
		return fmt.Errorf("dump needs <addr> <len> <file>")
	}
	addr, err1 := strconv.ParseUint(args[0], 0, 32)
	length, err2 := strconv.ParseUint(args[1], 0, 32)
	if err1 != nil || err2 != nil {
		return fmt.Errorf("invalid address or length")
	}
	b, err := park(wait)
	if err != nil {
		return err
	}
	defer b.Close()

	end := addr + length
	if end > 1<<32 {
		return fmt.Errorf("address plus length passes 4 GB")
	}
	out := make([]byte, 0, length)
	for a := addr; a < end; a += 64 {
		n := min(64, int(end-a))
		chunk, err := b.readMem(uint32(a), n)
		if err != nil {
			return fmt.Errorf("read at 0x%x: %v", a, err)
		}
		out = append(out, chunk...)
	}
	if err := os.WriteFile(args[2], out, 0o644); err != nil {
		return err
	}
	logf("saved %d bytes from 0x%x to %s", len(out), addr, args[2])
	return nil
}
