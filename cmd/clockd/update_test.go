package main

import (
	"bytes"
	"debug/elf"
	"encoding/binary"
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
