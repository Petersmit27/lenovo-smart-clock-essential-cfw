package main

import (
	"debug/elf"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"syscall"
)

const (
	binaryPath = "/data/cfw/clockd"
	uploadPath = binaryPath + ".upload"
	maxUpload  = 16 << 20
)

func (w *webUI) updatePage(rw http.ResponseWriter, r *http.Request) {
	running, _ := os.Executable()
	data := map[string]any{"Running": running, "Build": buildDate}
	if r.Method == http.MethodPost && w.status.Load().Setup {
		rw.WriteHeader(http.StatusForbidden)
		data["Errors"] = []string{"updates are refused while the setup hotspot runs, because anyone in range can use it"}
		render(rw, "update", data)
		return
	}
	if r.Method == http.MethodPost {
		size, err := install(r)
		if err != nil {
			rw.WriteHeader(http.StatusBadRequest)
			data["Errors"] = []string{err.Error()}
			render(rw, "update", data)
			return
		}
		log.Printf("update: installed %d bytes as %s, the previous binary is %s.prev; exiting", size, binaryPath, binaryPath)
		data["Saved"] = true
		render(rw, "update", data)
		http.NewResponseController(rw).Flush()
		syscall.Kill(os.Getpid(), syscall.SIGTERM)
		return
	}
	render(rw, "update", data)
}

// install writes the upload next to the binary, checks it and moves it in
// place, keeping the current binary as the start script's fallback.
func install(r *http.Request) (int64, error) {
	form, err := r.MultipartReader()
	if err != nil {
		return 0, err
	}
	part, err := form.NextPart()
	if err != nil || part.FormName() != "binary" {
		return 0, errors.New("no file in the form")
	}
	f, err := os.OpenFile(uploadPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o755)
	if errors.Is(err, fs.ErrExist) {
		return 0, errors.New("another upload is running")
	}
	if err != nil {
		return 0, err
	}
	defer os.Remove(uploadPath)
	size, err := io.Copy(f, part)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return 0, err
	}
	if err := checkBinary(uploadPath); err != nil {
		return 0, err
	}
	if err := os.Rename(binaryPath, binaryPath+".prev"); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return 0, err
	}
	return size, os.Rename(uploadPath, binaryPath)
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
