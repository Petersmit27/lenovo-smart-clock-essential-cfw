package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"debug/elf"
	"encoding/binary"
	"encoding/hex"
	"fmt"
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
		r := httptest.NewRequest("POST", path, strings.NewReader("sha256="+hash))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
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
	other := append(bytes.Clone(good), 0)
	upload(other)
	if rw := post("/update/install"); rw.Code != http.StatusBadRequest || !strings.Contains(rw.Body.String(), "another file was uploaded") {
		t.Errorf("install of an upload that was replaced: %d\n%s", rw.Code, rw.Body)
	}
	if kept, _ := os.ReadFile(binaryPath); string(kept) != "old" {
		t.Error("the replaced upload was installed")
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

func wakeArchive(t *testing.T, helper []byte, extra ...string) []byte {
	return wakeArchiveWith(t, helper, func(w *tar.Writer) {
		for _, name := range extra {
			w.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: 1, Typeflag: tar.TypeReg})
			w.Write([]byte("x"))
		}
	})
}

func wakeArchiveWith(t *testing.T, helper []byte, extra func(w *tar.Writer)) []byte {
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	w := tar.NewWriter(z)
	add := func(name string, data []byte) {
		w.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(data)), Typeflag: tar.TypeReg})
		w.Write(data)
	}
	add("wakeword", helper)
	w.WriteHeader(&tar.Header{Name: "wakeword-models/", Mode: 0o755, Typeflag: tar.TypeDir})
	add("wakeword-models/okay_nabu.json", []byte(`{"type": "micro", "wake_word": "Okay Nabu", "model": "okay_nabu.tflite", "version": 2,
		"micro": {"probability_cutoff": 0.97, "feature_step_size": 10, "sliding_window_size": 5, "tensor_arena_size": 26080}}`))
	add("wakeword-models/okay_nabu.tflite", []byte("model"))
	add("wakeword-models/licenses/LICENSE", []byte("Apache"))
	extra(w)
	w.Close()
	z.Close()
	return b.Bytes()
}

func TestWakeWordUpload(t *testing.T) {
	dir := t.TempDir()
	paths, exit := [6]string{binaryPath, uploadPath, partPath, wakeHelperPath, wakeModelsDir, wakeStage}, exitSelf
	t.Cleanup(func() {
		binaryPath, uploadPath, partPath, wakeHelperPath, wakeModelsDir, wakeStage = paths[0], paths[1], paths[2], paths[3], paths[4], paths[5]
		exitSelf = exit
	})
	binaryPath, uploadPath, partPath = filepath.Join(dir, "clockd"), filepath.Join(dir, "clockd.upload"), filepath.Join(dir, "clockd.upload.part")
	wakeHelperPath, wakeModelsDir = filepath.Join(dir, "bin", "wakeword"), filepath.Join(dir, "bin", "wakeword-models")
	wakeStage = wakeHelperPath + ".upload"
	exited := false
	exitSelf = func() { exited = true }
	os.MkdirAll(wakeModelsDir, 0o700)
	os.WriteFile(filepath.Join(wakeModelsDir, "old.json"), []byte("{}"), 0o644)
	ui := testUI(t, true)
	h := ui.handler()
	cookie := loginCookie(t, ui)
	helper, _ := os.ReadFile(elfFile(t, elf.ELFCLASS32, elf.EM_ARM, elf.ET_EXEC, elf.PT_LOAD))
	request := func(path string, content []byte) *httptest.ResponseRecorder {
		var body bytes.Buffer
		r := httptest.NewRequest("POST", path, &body)
		if content != nil {
			form := multipart.NewWriter(&body)
			part, _ := form.CreateFormFile("binary", "clockd-wakeword.tar.gz")
			part.Write(content)
			form.Close()
			r = httptest.NewRequest("POST", path, &body)
			r.Header.Set("Content-Type", form.FormDataContentType())
		}
		r.AddCookie(cookie)
		rw := httptest.NewRecorder()
		h.ServeHTTP(rw, r)
		return rw
	}

	link := func(typ byte, name, target string) []byte {
		return wakeArchiveWith(t, helper, func(w *tar.Writer) {
			w.WriteHeader(&tar.Header{Name: name, Linkname: target, Mode: 0o777, Typeflag: typ})
		})
	}
	big := wakeArchiveWith(t, helper, func(w *tar.Writer) {
		w.WriteHeader(&tar.Header{Name: "wakeword-models/big.tflite", Mode: 0o644, Size: maxUnpacked, Typeflag: tar.TypeReg})
		w.Write(make([]byte, maxUnpacked))
	})
	many := wakeArchiveWith(t, helper, func(w *tar.Writer) {
		for i := range maxEntries {
			w.WriteHeader(&tar.Header{Name: fmt.Sprintf("wakeword-models/%d", i), Mode: 0o644, Typeflag: tar.TypeReg})
		}
	})
	for _, bad := range [][]byte{
		wakeArchive(t, []byte("not a binary")), wakeArchive(t, helper, "../evil"), wakeArchive(t, helper, "clockd"),
		wakeArchive(t, helper, "/wakeword-models/abs"), wakeArchive(t, helper, "wakeword-models/../../evil"),
		wakeArchive(t, helper, "wakeword-models/okay_nabu.tflite"), wakeArchive(t, helper, "wakeword"),
		link(tar.TypeSymlink, "wakeword-models/link", "/data"), link(tar.TypeLink, "wakeword-models/hard", "wakeword"),
		link(tar.TypeChar, "wakeword-models/dev", ""), link(tar.TypeFifo, "wakeword-models/fifo", ""),
		big, many, []byte{0x1f, 0x8b, 0, 1, 2},
	} {
		rw := request("/update", bad)
		if bytes.Equal(bad, big) || bytes.Equal(bad, many) {
			if !strings.Contains(rw.Body.String(), "larger than 8 MB or 64 files") {
				t.Errorf("a large archive: %s", rw.Body)
			}
		}
		if rw.Code != http.StatusBadRequest || !strings.Contains(rw.Body.String(), "not a wake word archive") {
			t.Errorf("a bad archive: %d\n%s", rw.Code, rw.Body)
		}
		for _, left := range []string{wakeStage, wakeStage + ".part", partPath} {
			if _, err := os.Stat(left); err == nil {
				t.Errorf("a refused archive left %s", left)
			}
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "evil")); err == nil {
		t.Error("an entry was written outside the directory")
	}

	good := wakeArchive(t, helper)
	sum := sha256.Sum256(good)
	rw := request("/update", good)
	if rw.Code != http.StatusOK || !strings.Contains(rw.Body.String(), hex.EncodeToString(sum[:])) || !strings.Contains(rw.Body.String(), "Uploaded wake word helper") || exited {
		t.Errorf("upload: %d\n%s", rw.Code, rw.Body)
	}
	r := httptest.NewRequest("POST", "/update/install", strings.NewReader("sha256="+hex.EncodeToString(sum[:])))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.AddCookie(cookie)
	rw = httptest.NewRecorder()
	h.ServeHTTP(rw, r)
	models, err := loadWakeModels(wakeModelsDir)
	installed, _ := os.ReadFile(wakeHelperPath)
	if rw.Code != http.StatusOK || exited || !strings.Contains(rw.Body.String(), "helper is installed") || err != nil || len(models) != 1 || models[0].ID != "okay_nabu" || !bytes.Equal(installed, helper) {
		t.Errorf("install: %d exited %t, models %+v %v\n%s", rw.Code, exited, models, err, rw.Body)
	}
	if info, err := os.Stat(wakeHelperPath); err != nil || info.Mode().Perm() != 0o755 {
		t.Errorf("helper %v %v", info, err)
	}
	for _, gone := range []string{wakeStage, wakeModelsDir + ".prev", filepath.Join(wakeModelsDir, "old.json")} {
		if _, err := os.Stat(gone); err == nil {
			t.Errorf("%s is left", gone)
		}
	}
}
