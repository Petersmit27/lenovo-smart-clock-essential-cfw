package main

import (
	"bytes"
	"crypto/sha256"
	"debug/elf"
	"encoding/binary"
	"encoding/hex"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func elfFile(t *testing.T, class elf.Class, machine elf.Machine, typ elf.Type, progs ...elf.ProgType) string {
	var b bytes.Buffer
	ident := [elf.EI_NIDENT]byte{0x7f, 'E', 'L', 'F', byte(class), byte(elf.ELFDATA2LSB), byte(elf.EV_CURRENT)}
	if class == elf.ELFCLASS64 {
		binary.Write(&b, binary.LittleEndian, elf.Header64{Ident: ident, Type: uint16(typ), Machine: uint16(machine), Version: 1, Ehsize: 64})
	} else {
		binary.Write(&b, binary.LittleEndian, elf.Header32{Ident: ident, Type: uint16(typ), Machine: uint16(machine), Version: 1,
			Phoff: 52, Ehsize: 52, Phentsize: 32, Phnum: uint16(len(progs))})
		for _, p := range progs {
			binary.Write(&b, binary.LittleEndian, elf.Prog32{Type: uint32(p)})
		}
	}
	path := filepath.Join(t.TempDir(), "clockd")
	os.WriteFile(path, b.Bytes(), 0o755)
	return path
}

func TestCheckBinary(t *testing.T) {
	text := filepath.Join(t.TempDir(), "text")
	os.WriteFile(text, []byte("not a binary\n"), 0o644)
	for _, c := range []struct {
		path, problem string
	}{
		{elfFile(t, elf.ELFCLASS32, elf.EM_ARM, elf.ET_EXEC, elf.PT_LOAD), ""},
		{text, "not an ELF binary"},
		{elfFile(t, elf.ELFCLASS64, elf.EM_X86_64, elf.ET_EXEC), "not 32-bit ARM"},
		{elfFile(t, elf.ELFCLASS32, elf.EM_386, elf.ET_EXEC), "not 32-bit ARM"},
		{elfFile(t, elf.ELFCLASS32, elf.EM_ARM, elf.ET_DYN), "not an executable"},
		{elfFile(t, elf.ELFCLASS32, elf.EM_ARM, elf.ET_EXEC, elf.PT_INTERP, elf.PT_LOAD), "dynamically linked"},
	} {
		err := checkBinary(c.path)
		if c.problem == "" && err != nil || c.problem != "" && (err == nil || !strings.Contains(err.Error(), c.problem)) {
			t.Errorf("%s: %v, want %q", c.path, err, c.problem)
		}
	}
}

func TestUpdateFlow(t *testing.T) {
	dir := t.TempDir()
	paths, exit := [3]string{binaryPath, uploadPath, partPath}, exitSelf
	t.Cleanup(func() { binaryPath, uploadPath, partPath, exitSelf = paths[0], paths[1], paths[2], exit })
	binaryPath, uploadPath, partPath = filepath.Join(dir, "clockd"), filepath.Join(dir, "clockd.upload"), filepath.Join(dir, "clockd.upload.part")
	exited := false
	exitSelf = func() { exited = true }
	os.WriteFile(binaryPath, []byte("old"), 0o755)
	ui := testUI(t, true)
	h := ui.handler()
	cookie := loginCookie(t, ui)
	good, _ := os.ReadFile(elfFile(t, elf.ELFCLASS32, elf.EM_ARM, elf.ET_EXEC, elf.PT_LOAD))
	sum := sha256.Sum256(good)
	hash := hex.EncodeToString(sum[:])
	upload := func(content []byte) *httptest.ResponseRecorder {
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		part, _ := form.CreateFormFile("binary", "clockd")
		part.Write(content)
		form.Close()
		r := httptest.NewRequest("POST", "/update", &body)
		r.Header.Set("Content-Type", form.FormDataContentType())
		r.AddCookie(cookie)
		rw := httptest.NewRecorder()
		h.ServeHTTP(rw, r)
		return rw
	}
	get := func(path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", path, nil)
		r.AddCookie(cookie)
		rw := httptest.NewRecorder()
		h.ServeHTTP(rw, r)
		return rw
	}
	post := func(path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", path, nil)
		r.AddCookie(cookie)
		rw := httptest.NewRecorder()
		h.ServeHTTP(rw, r)
		return rw
	}

	if rw := upload([]byte("not a binary")); rw.Code != http.StatusBadRequest || !strings.Contains(rw.Body.String(), "not an ELF binary") {
		t.Errorf("a text file: %d\n%s", rw.Code, rw.Body)
	}
	if _, err := os.Stat(uploadPath); err == nil {
		t.Error("a refused upload was kept")
	}
	if rw := post("/update/install"); rw.Code != http.StatusBadRequest || !strings.Contains(rw.Body.String(), "no uploaded binary") {
		t.Errorf("install without an upload: %d", rw.Code)
	}

	rw := upload(good)
	if rw.Code != http.StatusOK || !strings.Contains(rw.Body.String(), hash) || !strings.Contains(rw.Body.String(), ">Install and restart<") || !strings.Contains(rw.Body.String(), `formaction="/update/cancel"`) {
		t.Errorf("upload: %d\n%s", rw.Code, rw.Body)
	}
	if kept, _ := os.ReadFile(uploadPath); !bytes.Equal(kept, good) || exited {
		t.Error("the upload is not waiting next to the binary")
	}
	if rw := get("/update"); !strings.Contains(rw.Body.String(), hash) {
		t.Error("the update page forgot the upload")
	}
	if rw := post("/update/cancel"); rw.Code != http.StatusSeeOther || rw.Header().Get("Location") != "/update" {
		t.Errorf("cancel: %d %s", rw.Code, rw.Header().Get("Location"))
	}
	if _, err := os.Stat(uploadPath); err == nil {
		t.Error("cancel kept the upload")
	}
	if rw := get("/update"); strings.Contains(rw.Body.String(), hash) || !strings.Contains(rw.Body.String(), `type="file"`) {
		t.Error("the update page still shows the cancelled upload")
	}

	upload(good)
	os.Remove(uploadPath)
	if rw := get("/update"); strings.Contains(rw.Body.String(), hash) {
		t.Error("the update page shows an upload whose file is gone")
	}
	upload(good)
	rw = post("/update/install")
	installed, _ := os.ReadFile(binaryPath)
	previous, _ := os.ReadFile(binaryPath + ".prev")
	if rw.Code != http.StatusOK || !strings.Contains(rw.Body.String(), "Installed.") || !bytes.Equal(installed, good) || string(previous) != "old" || !exited {
		t.Errorf("install: %d exited %t\n%s", rw.Code, exited, rw.Body)
	}
	if _, err := os.Stat(uploadPath); err == nil {
		t.Error("the upload is still there after installing")
	}
}
