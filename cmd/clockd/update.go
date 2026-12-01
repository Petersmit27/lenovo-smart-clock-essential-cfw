package main

import (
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
	"syscall"
)

const maxUpload = 16 << 20

var (
	binaryPath = "/data/cfw/clockd"
	uploadPath = binaryPath + ".upload"
	partPath   = uploadPath + ".part"
	exitSelf   = func() { syscall.Kill(os.Getpid(), syscall.SIGTERM) }
)

// upload is a binary that passed the check and waits for the person to
// compare its hash and confirm.
type upload struct {
	SHA256 string
	Size   int64
}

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
		if _, err := os.Stat(uploadPath); err == nil {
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
	if _, err := os.Stat(uploadPath); u == nil || !w.upload.CompareAndSwap(u, nil) || err != nil {
		rw.WriteHeader(http.StatusBadRequest)
		w.renderUpdate(rw, map[string]any{"Errors": []string{"there is no uploaded binary to install"}})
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
	if w.upload.Swap(nil) != nil && os.Remove(uploadPath) == nil {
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
	if err := checkBinary(partPath); err != nil {
		return nil, err
	}
	if err := os.Rename(partPath, uploadPath); err != nil {
		return nil, err
	}
	return &upload{SHA256: hex.EncodeToString(hash.Sum(nil)), Size: size}, nil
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
