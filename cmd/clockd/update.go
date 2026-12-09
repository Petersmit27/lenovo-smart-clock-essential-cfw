package main

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"syscall"
)

const maxUpload = 16 << 20

var (
	binaryPath = "/data/cfw/clockd"
	uploadPath = binaryPath + ".upload"
	partPath   = uploadPath + ".part"
	exitSelf   = func() { syscall.Kill(os.Getpid(), syscall.SIGTERM) }
)

// upload is a binary, or the wake word archive, that passed the check and
// waits for the person to compare its hash and confirm.
type upload struct {
	SHA256 string
	Size   int64
	// WakeWord: the archive, unpacked in wakeStage.
	WakeWord bool
}

var wakeStage = wakeHelperPath + ".upload"

// maxUnpacked limits the wake word archive's unpacked size.
const maxUnpacked = 32 << 20

func (w *webUI) updatePage(rw http.ResponseWriter, r *http.Request) {
	data := map[string]any{}
	if r.Method == http.MethodPost {
		u, err := receive(r)
		if err != nil {
			rw.WriteHeader(http.StatusBadRequest)
			data["Errors"] = []string{err.Error()}
		} else {
			w.upload.Store(u)
			log.Printf("update: received %d bytes, SHA-256 %s, waiting for confirmation", u.Size, u.SHA256)
		}
	}
	w.renderUpdate(rw, data)
}

func (w *webUI) renderUpdate(rw http.ResponseWriter, data map[string]any) {
	running, _ := os.Executable()
	data["Running"], data["Build"] = running, buildDate
	if u := w.upload.Load(); u != nil {
		if _, err := os.Stat(pendingPath(u)); err == nil {
			data["Pending"] = u
		} else {
			w.upload.Store(nil)
		}
	}
	render(rw, "update", data)
}

// installUpdate moves the confirmed upload in place, keeping the running
// binary as the start script's fallback, and exits so that the script
// starts the new one.
func (w *webUI) installUpdate(rw http.ResponseWriter, r *http.Request) {
	u := w.upload.Load()
	if u == nil || !w.upload.CompareAndSwap(u, nil) {
		rw.WriteHeader(http.StatusBadRequest)
		w.renderUpdate(rw, map[string]any{"Errors": []string{"there is no uploaded binary to install"}})
		return
	}
	if _, err := os.Stat(pendingPath(u)); err != nil {
		rw.WriteHeader(http.StatusBadRequest)
		w.renderUpdate(rw, map[string]any{"Errors": []string{"there is no uploaded binary to install"}})
		return
	}
	if u.WakeWord {
		if err := installWakeWord(); err != nil {
			rw.WriteHeader(http.StatusInternalServerError)
			w.renderUpdate(rw, map[string]any{"Errors": []string{err.Error()}})
			return
		}
		log.Printf("update: installed the wake word helper and models (SHA-256 %s) in %s", u.SHA256, filepath.Dir(wakeHelperPath))
		w.renderUpdate(rw, map[string]any{"WakeInstalled": true})
		return
	}
	if err := os.Rename(binaryPath, binaryPath+".prev"); err != nil && !errors.Is(err, fs.ErrNotExist) {
		rw.WriteHeader(http.StatusInternalServerError)
		w.renderUpdate(rw, map[string]any{"Errors": []string{err.Error()}})
		return
	}
	if err := os.Rename(uploadPath, binaryPath); err != nil {
		os.Rename(binaryPath+".prev", binaryPath)
		rw.WriteHeader(http.StatusInternalServerError)
		w.renderUpdate(rw, map[string]any{"Errors": []string{err.Error()}})
		return
	}
	log.Printf("update: installed %d bytes (SHA-256 %s) as %s, the previous binary is %s.prev; exiting", u.Size, u.SHA256, binaryPath, binaryPath)
	w.renderUpdate(rw, map[string]any{"Saved": true})
	http.NewResponseController(rw).Flush()
	exitSelf()
}

func (w *webUI) cancelUpdate(rw http.ResponseWriter, r *http.Request) {
	if u := w.upload.Swap(nil); u != nil && os.RemoveAll(pendingPath(u)) == nil {
		log.Printf("update: upload removed")
	}
	http.Redirect(rw, r, "/update", http.StatusSeeOther)
}

// receive streams the upload next to the binary, checks it and keeps it as
// clockd.upload until it is confirmed, replacing an earlier one.
func receive(r *http.Request) (*upload, error) {
	form, err := r.MultipartReader()
	if err != nil {
		return nil, err
	}
	part, err := form.NextPart()
	if err != nil || part.FormName() != "binary" {
		return nil, errors.New("no file in the form")
	}
	f, err := os.OpenFile(partPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o755)
	if errors.Is(err, fs.ErrExist) {
		return nil, errors.New("another upload is running")
	}
	if err != nil {
		return nil, err
	}
	defer os.Remove(partPath)
	hash := sha256.New()
	size, err := io.Copy(io.MultiWriter(f, hash), part)
	if err == nil {
		err = f.Chmod(0o755)
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return nil, err
	}
	u := &upload{SHA256: hex.EncodeToString(hash.Sum(nil)), Size: size}
	if gzipped(partPath) {
		u.WakeWord = true
		return u, unpackWakeWord(partPath, wakeStage)
	}
	if err := checkBinary(partPath); err != nil {
		return nil, err
	}
	if err := os.Rename(partPath, uploadPath); err != nil {
		return nil, err
	}
	return u, nil
}

func pendingPath(u *upload) string {
	if u.WakeWord {
		return wakeStage
	}
	return uploadPath
}

func gzipped(name string) bool {
	f, err := os.Open(name)
	if err != nil {
		return false
	}
	defer f.Close()
	magic := make([]byte, 2)
	_, err = io.ReadFull(f, magic)
	return err == nil && magic[0] == 0x1f && magic[1] == 0x8b
}

// unpackWakeWord unpacks the wake word archive into dir, replacing an
// earlier one, and checks it: only the helper, a static 32-bit ARM
// binary named wakeword, and the directory wakeword-models with at least
// one model.
func unpackWakeWord(archive, dir string) error {
	os.RemoveAll(dir)
	err := unpack(archive, dir)
	if err == nil {
		err = checkBinary(filepath.Join(dir, "wakeword"))
	}
	if err == nil {
		var models []wakeModel
		models, err = loadWakeModels(filepath.Join(dir, "wakeword-models"))
		if err == nil && len(models) == 0 {
			err = errors.New("no wake word models in wakeword-models")
		}
	}
	if err != nil {
		os.RemoveAll(dir)
		return fmt.Errorf("not a wake word archive: %v", err)
	}
	return nil
}

func unpack(archive, dir string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	z, err := gzip.NewReader(bufio.NewReader(f))
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	r := tar.NewReader(io.LimitReader(z, maxUnpacked))
	for {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		name := path.Clean(h.Name)
		if name != "wakeword" && name != "wakeword-models" && !strings.HasPrefix(name, "wakeword-models/") || strings.Contains(name, "..") {
			return fmt.Errorf("unexpected entry %s", h.Name)
		}
		target := filepath.Join(dir, filepath.FromSlash(name))
		switch h.Typeflag {
		case tar.TypeDir:
			err = os.MkdirAll(target, 0o700)
		case tar.TypeReg:
			err = writeEntry(target, r, map[bool]os.FileMode{true: 0o755, false: 0o644}[name == "wakeword"])
		default:
			err = fmt.Errorf("%s is not a file or a directory", h.Name)
		}
		if err != nil {
			return err
		}
	}
}

func writeEntry(name string, r io.Reader, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, r)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}

// installWakeWord moves the unpacked helper and models in place of the
// installed ones.
func installWakeWord() error {
	old := wakeModelsDir + ".prev"
	os.RemoveAll(old)
	if err := os.Rename(wakeModelsDir, old); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Rename(filepath.Join(wakeStage, "wakeword-models"), wakeModelsDir); err != nil {
		os.Rename(old, wakeModelsDir)
		return err
	}
	if err := os.Rename(filepath.Join(wakeStage, "wakeword"), wakeHelperPath); err != nil {
		return err
	}
	os.RemoveAll(old)
	return os.RemoveAll(wakeStage)
}

// checkBinary accepts a static executable for 32-bit ARM: the clock has no
// loader or libraries for anything else.
func checkBinary(path string) error {
	f, err := elf.Open(path)
	if err != nil {
		return fmt.Errorf("incomplete, or not an ELF binary: %v", err)
	}
	defer f.Close()
	if f.Class != elf.ELFCLASS32 || f.Machine != elf.EM_ARM {
		return fmt.Errorf("built for %s %s, not 32-bit ARM", f.Class, f.Machine)
	}
	for _, p := range f.Progs {
		if p.Type == elf.PT_INTERP {
			return errors.New("dynamically linked; build clockd with CGO_ENABLED=0")
		}
	}
	if f.Type != elf.ET_EXEC {
		return fmt.Errorf("%s, not an executable", f.Type)
	}
	return nil
}
