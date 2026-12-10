package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func sumLine(name string, data []byte) string {
	s := sha256.Sum256(data)
	return hex.EncodeToString(s[:]) + "  " + name + "\n"
}

func TestCheckSum(t *testing.T) {
	sums := []byte(sumLine("other", []byte("x")) + strings.ToUpper(sumLine("a.tar.gz", []byte("abc"))[:64]) + " *a.tar.gz\n")
	if err := checkSum(sums, "a.tar.gz", []byte("abc")); err != nil {
		t.Errorf("good file: %v", err)
	}
	if err := checkSum(sums, "a.tar.gz", []byte("abd")); err == nil {
		t.Error("changed file accepted")
	}
	if err := checkSum(sums, "b", []byte("abc")); err == nil {
		t.Error("file without a line accepted")
	}
}

func TestDownload(t *testing.T) {
	files := map[string][]byte{"/v1/f.bin": []byte("payload"), "/v1/bad.bin": []byte("changed")}
	files["/v1/SHA256SUMS"] = []byte(sumLine("f.bin", files["/v1/f.bin"]) + sumLine("bad.bin", []byte("original")))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if data, ok := files[r.URL.Path]; ok {
			w.Write(data)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	dir := t.TempDir()
	file, err := download(srv.URL+"/v1/f.bin", dir)
	if data, _ := os.ReadFile(file); err != nil || string(data) != "payload" {
		t.Errorf("good download: %q, %v", data, err)
	}
	if _, err := download(srv.URL+"/v1/bad.bin", dir); err == nil || !strings.Contains(err.Error(), "differs") {
		t.Errorf("changed file: %v", err)
	}
	if _, err := download(srv.URL+"/v2/f.bin", dir); err == nil || !strings.Contains(err.Error(), "404") || !strings.Contains(err.Error(), "give the archive's path") {
		t.Errorf("missing release: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "bad.bin")); err == nil {
		t.Error("the changed file was kept")
	}
}

func TestReleaseFolder(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "clockd"), []byte("binary"), 0o644)
	os.WriteFile(filepath.Join(dir, "dnsmasq.conf"), []byte("edited"), 0o644)
	os.WriteFile(filepath.Join(dir, "SHA256SUMS"), []byte(sumLine("clockd", []byte("binary"))+sumLine("dnsmasq.conf", []byte("conf"))), 0o644)
	defer func(old string) { releaseURL = old }(releaseURL)
	releaseURL = dir
	if file, err := releaseFile("clockd", t.TempDir()); err != nil || file != filepath.Join(dir, "clockd") {
		t.Errorf("clockd: %s, %v", file, err)
	}
	if _, err := releaseFile("dnsmasq.conf", t.TempDir()); err == nil {
		t.Error("changed file accepted")
	}
	releaseURL = ""
	if _, err := releaseFile("clockd", t.TempDir()); err != errNoRelease {
		t.Errorf("no release: %v", err)
	}
}

func armELF(interp bool) []byte {
	h := make([]byte, 52)
	copy(h, "\x7fELF\x01\x01\x01")
	binary.LittleEndian.PutUint16(h[16:], 2)
	binary.LittleEndian.PutUint16(h[18:], 40)
	binary.LittleEndian.PutUint32(h[20:], 1)
	binary.LittleEndian.PutUint16(h[40:], 52)
	if !interp {
		return h
	}
	binary.LittleEndian.PutUint32(h[28:], 52)
	binary.LittleEndian.PutUint16(h[42:], 32)
	binary.LittleEndian.PutUint16(h[44:], 1)
	p := make([]byte, 32)
	binary.LittleEndian.PutUint32(p[0:], 3)
	return append(h, p...)
}

func wakeArchive(t *testing.T, entries map[string][]byte) string {
	var buf bytes.Buffer
	z := gzip.NewWriter(&buf)
	w := tar.NewWriter(z)
	for name, data := range entries {
		h := &tar.Header{Name: name, Mode: 0o644, Size: int64(len(data)), Typeflag: tar.TypeReg}
		if data == nil {
			h.Typeflag = tar.TypeDir
		}
		w.WriteHeader(h)
		w.Write(data)
	}
	w.Close()
	z.Close()
	file := filepath.Join(t.TempDir(), wakewordName)
	os.WriteFile(file, buf.Bytes(), 0o644)
	return file
}

func TestCheckWakewordArchive(t *testing.T) {
	good := map[string][]byte{"wakeword": armELF(false), "wakeword-models/": nil, "wakeword-models/a.json": []byte("{}"), "wakeword-models/a.tflite": []byte("m")}
	if err := checkWakewordArchive(wakeArchive(t, good)); err != nil {
		t.Errorf("good archive: %v", err)
	}
	for name, change := range map[string]func(map[string][]byte){
		"no helper":      func(m map[string][]byte) { delete(m, "wakeword") },
		"no manifest":    func(m map[string][]byte) { delete(m, "wakeword-models/a.json") },
		"dynamic helper": func(m map[string][]byte) { m["wakeword"] = armELF(true) },
		"text helper":    func(m map[string][]byte) { m["wakeword"] = []byte("#!/bin/sh\n") },
		"other entry":    func(m map[string][]byte) { m["clockd"] = []byte("x") },
		"escape":         func(m map[string][]byte) { m["wakeword-models/../../x"] = []byte("x") },
	} {
		m := map[string][]byte{}
		for k, v := range good {
			m[k] = v
		}
		change(m)
		err := checkWakewordArchive(wakeArchive(t, m))
		if err == nil || name == "dynamic helper" && !strings.Contains(err.Error(), "statically") {
			t.Errorf("%s: got %v", name, err)
		}
	}
	plain := filepath.Join(t.TempDir(), "x.tar.gz")
	os.WriteFile(plain, []byte("not gzip"), 0o644)
	if err := checkWakewordArchive(plain); err == nil {
		t.Error("not gzip: accepted")
	}
}

func TestWakewordInstallCleansUp(t *testing.T) {
	archive := wakeArchive(t, map[string][]byte{"wakeword": armELF(false), "wakeword-models/a.json": []byte("{}")})
	sum, _ := localMD5(archive)
	for _, reply := range []string{"", sum + "\n"} {
		log := fakeADB(t, "", reply)
		if err := installWakeword(archive); err == nil {
			t.Fatalf("reply %q: no error", reply)
		}
		calls, _ := os.ReadFile(log)
		if !strings.HasSuffix(string(calls), "shell rm -rf /data/cfw/wakeword.tar.gz /data/cfw/bin/wakeword.new\n") {
			t.Errorf("reply %q: adb calls:\n%s", reply, calls)
		}
		if unpacked := strings.Contains(string(calls), "busybox tar"); unpacked != (reply != "") {
			t.Errorf("reply %q: unpack ran: %t", reply, unpacked)
		}
	}
}
