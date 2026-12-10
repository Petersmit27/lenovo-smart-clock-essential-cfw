package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"debug/elf"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

const wakewordName = "clockd-wakeword.tar.gz"

// wakewordArchive finds the archive to install: arg, a file or a URL;
// without it, the release's; without a release, the one that
// scripts/build_wakeword.sh left in the repository. It returns "" when
// there is none.
func wakewordArchive(arg, dir string) (string, error) {
	var file string
	var err error
	switch {
	case isURL(arg):
		file, err = download(arg, dir)
	case arg != "":
		file, err = filepath.Abs(arg)
	case releaseURL != "":
		file, err = releaseFile(wakewordName, dir)
	default:
		if chdirRepo() != nil {
			return "", nil
		}
		if _, err := os.Stat(filepath.Join("build", wakewordName)); err != nil {
			return "", nil
		}
		file, err = filepath.Abs(filepath.Join("build", wakewordName))
	}
	if err != nil {
		return "", err
	}
	if err := checkWakewordArchive(file); err != nil {
		return "", fmt.Errorf("%s: %w", file, err)
	}
	return file, nil
}

// checkWakewordArchive accepts what clockd's Update page accepts: the
// helper wakeword, a static 32-bit ARM binary, and wakeword-models with at
// least one manifest, nothing else.
func checkWakewordArchive(file string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("not a wake word archive: %v", err)
	}
	r := tar.NewReader(io.LimitReader(z, maxDownload))
	var helper []byte
	manifests := 0
	for {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("not a wake word archive: %v", err)
		}
		name := path.Clean(h.Name)
		if name != "wakeword" && name != "wakeword-models" && !strings.HasPrefix(name, "wakeword-models/") || strings.Contains(name, "..") {
			return fmt.Errorf("not a wake word archive: unexpected entry %s", h.Name)
		}
		switch {
		case h.Typeflag == tar.TypeDir:
		case h.Typeflag != tar.TypeReg:
			return fmt.Errorf("not a wake word archive: %s is not a file or a directory", h.Name)
		case name == "wakeword":
			if helper, err = io.ReadAll(r); err != nil {
				return fmt.Errorf("not a wake word archive: %v", err)
			}
		case path.Dir(name) == "wakeword-models" && strings.HasSuffix(name, ".json"):
			manifests++
		}
	}
	if helper == nil {
		return errors.New("not a wake word archive: no wakeword helper")
	}
	if manifests == 0 {
		return errors.New("not a wake word archive: no models in wakeword-models")
	}
	return checkARMBinary(helper)
}

func checkARMBinary(data []byte) error {
	e, err := elf.NewFile(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("the helper is not an ELF binary: %v", err)
	}
	if e.Class != elf.ELFCLASS32 || e.Machine != elf.EM_ARM {
		return errors.New("the helper is not a 32-bit ARM binary")
	}
	for _, p := range e.Progs {
		if p.Type == elf.PT_INTERP {
			return errors.New("the helper is not statically linked")
		}
	}
	return nil
}

// installWakeword unpacks the archive next to the installed helper and
// models, and replaces them only when the unpacked copy is complete.
func installWakeword(archive string) error {
	if err := clockPrint("mkdir -p /data/cfw/bin"); err != nil {
		return err
	}
	defer cleanUp("rm -rf /data/cfw/wakeword.tar.gz /data/cfw/bin/wakeword.new")
	if err := adb("push", archive, "/data/cfw/wakeword.tar.gz"); err != nil {
		return err
	}
	remote, err := remoteMD5("/data/cfw/wakeword.tar.gz")
	if err != nil {
		return err
	}
	if local, err := localMD5(archive); err != nil || local != remote {
		if err == nil {
			err = errors.New("the copy of the wake word archive on the clock differs, nothing changed")
		}
		return err
	}
	out, err := clock(`set -e
    cd /data/cfw/bin
    rm -rf wakeword.new
    mkdir wakeword.new
    unpacked=yes
    busybox tar -xzf /data/cfw/wakeword.tar.gz -C wakeword.new || unpacked=no
    rm /data/cfw/wakeword.tar.gz
    if test $unpacked = no || ! test -f wakeword.new/wakeword || ! test -d wakeword.new/wakeword-models; then rm -rf wakeword.new; exit 1; fi
    rm -rf wakeword-models.prev
    if test -d wakeword-models; then mv wakeword-models wakeword-models.prev; fi
    mv wakeword.new/wakeword-models wakeword-models
    mv wakeword.new/wakeword wakeword
    rm -rf wakeword.new wakeword-models.prev
    sync
    echo installed`)
	if !strings.Contains(out, "installed") {
		if errors.Is(err, errInterrupted) {
			return err
		}
		fmt.Print(out)
		return errors.New("installing the wake word helper on the clock failed, the installed one is unchanged")
	}
	fmt.Println("installed the wake word helper in /data/cfw/bin; clockd finds it within a few seconds")
	return nil
}
