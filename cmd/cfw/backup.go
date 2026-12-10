package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type partition struct {
	dev  string
	size int64
	name string
}

var mtdLine = regexp.MustCompile(`(?m)^(mtd[0-9]+): ([0-9a-f]+) [0-9a-f]+ "([^"]+)"`)

func parseMTD(procMTD string) []partition {
	var parts []partition
	for _, m := range mtdLine.FindAllStringSubmatch(procMTD, -1) {
		size, _ := strconv.ParseInt(m[2], 16, 64)
		parts = append(parts, partition{m[1], size, m[3]})
	}
	return parts
}

// The stock adbd has no exec-out and adb shell uses a pty, so each dump is
// staged in /dev/shm and pulled.
func backup(out string) error {
	const stage = "/dev/shm/mtd.bin"
	if out == "" {
		out = "dumps/flash-" + time.Now().Format("20060102-150405")
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	procMTD, err := clock("cat /proc/mtd")
	if err != nil {
		return err
	}
	cmdline, err := clock("cat /proc/cmdline")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(out, "proc_mtd.txt"), []byte(procMTD), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(out, "cmdline.txt"), []byte(cmdline), 0o644); err != nil {
		return err
	}

	parts := parseMTD(procMTD)
	if len(parts) == 0 {
		return fmt.Errorf("no partitions in /proc/mtd: %q", procMTD)
	}
	sumsFile := filepath.Join(out, "md5sums.txt")
	if err := os.WriteFile(sumsFile, nil, 0o644); err != nil {
		return err
	}
	var sums strings.Builder
	defer cleanUp("rm -f " + stage)
	for _, p := range parts {
		name := p.dev + "-" + p.name + ".bin"
		file := filepath.Join(out, name)
		fmt.Printf("== %s (%s, %d KiB)\n", p.dev, p.name, p.size/1024)
		dd, err := clock("dd if=/dev/mtd/" + p.dev + "ro of=" + stage + " bs=4096 2>&1 | grep -v records")
		if err != nil {
			return err
		}
		for _, line := range strings.SplitAfter(dd, "\n") {
			if line != "" {
				fmt.Print("   " + line)
			}
		}
		remote, err := remoteMD5(stage)
		if err != nil {
			return err
		}
		if err := adb("pull", stage, file); err != nil {
			return err
		}
		if _, err := clock("rm -f " + stage); err != nil {
			return err
		}
		local, err := localMD5(file)
		if err != nil {
			return err
		}
		info, err := os.Stat(file)
		if err != nil {
			return err
		}
		if remote == local && info.Size() == p.size {
			fmt.Printf("   ok %s (%d bytes)\n", local, info.Size())
		} else {
			fmt.Printf("   MISMATCH remote=%s local=%s size=%d expected=%d\n", remote, local, info.Size(), p.size)
		}
		sums.WriteString(local + "  " + name + "\n")
		if err := os.WriteFile(sumsFile, []byte(sums.String()), 0o644); err != nil {
			return err
		}
	}
	return nil
}
