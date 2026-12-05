package main

import (
	"bytes"
	"debug/macho"
	"encoding/binary"
	"os"
	"strings"
	"testing"
)

// machOWith builds a 64-bit little-endian Mach-O header followed by the given
// load commands, each a (cmd, payload) pair.
func machOWith(commands ...[]byte) []byte {
	var body bytes.Buffer
	for _, c := range commands {
		body.Write(c)
	}
	var out bytes.Buffer
	for _, v := range []uint32{0xfeedfacf, 0x0100000c, 0, 2, uint32(len(commands)), uint32(body.Len()), 0, 0} {
		_ = binary.Write(&out, binary.LittleEndian, v)
	}
	out.Write(body.Bytes())
	return out.Bytes()
}

func loadCommand(cmd uint32, payload []byte) []byte {
	var out bytes.Buffer
	_ = binary.Write(&out, binary.LittleEndian, cmd)
	_ = binary.Write(&out, binary.LittleEndian, uint32(8+len(payload)))
	out.Write(payload)
	return out.Bytes()
}

func TestMachOUUIDReadsOnlyTheLoadCommands(t *testing.T) {
	uuid := bytes.Repeat([]byte{9}, 16)
	// An LC_SYMTAB whose symbol table lies far past the end of the file:
	// debug/macho would try to read it; machoUUID must not.
	symtab := make([]byte, 16)
	binary.LittleEndian.PutUint32(symtab[0:], 1<<30)  // symoff
	binary.LittleEndian.PutUint32(symtab[4:], 1<<20)  // nsyms
	binary.LittleEndian.PutUint32(symtab[8:], 1<<30)  // stroff
	binary.LittleEndian.PutUint32(symtab[12:], 1<<20) // strsize
	got, err := readMachOUUID(bytes.NewReader(machOWith(loadCommand(0x2, symtab), loadCommand(machoLoadUUID, uuid))))
	if err != nil || !bytes.Equal(got[:], uuid) {
		t.Fatalf("uuid %x, %v", got, err)
	}

	// The real test binary on macOS agrees with the header-only reader.
	if self, err := os.Executable(); err == nil {
		got, err := machoUUID(self)
		if err != nil && !strings.Contains(err.Error(), "not a thin Mach-O") {
			t.Fatalf("test binary: %v", err)
		}
		if f, openErr := macho.Open(self); openErr == nil {
			defer f.Close()
			found := false
			for _, load := range f.Loads {
				raw := load.Raw()
				if len(raw) == 24 && f.ByteOrder.Uint32(raw) == machoLoadUUID {
					found = bytes.Equal(raw[8:24], got[:])
				}
			}
			if !found {
				t.Fatalf("header-only UUID %x differs from debug/macho", got)
			}
		}
	}

	for name, data := range map[string][]byte{
		"empty":              nil,
		"ELF":                []byte("\x7fELF\x02\x01\x01\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00"),
		"universal":          append([]byte{0xca, 0xfe, 0xba, 0xbe}, make([]byte, 28)...),
		"no UUID":            machOWith(loadCommand(0x2, symtab)),
		"zero UUID":          machOWith(loadCommand(machoLoadUUID, make([]byte, 16))),
		"short UUID":         machOWith(loadCommand(machoLoadUUID, make([]byte, 8))),
		"truncated commands": machOWith(loadCommand(machoLoadUUID, uuid))[:40],
		"zero-size command":  machOWith(append(loadCommand(0x2, nil)[:4], 0, 0, 0, 0)),
		"command past the end": func() []byte {
			data := machOWith(loadCommand(machoLoadUUID, uuid))
			binary.LittleEndian.PutUint32(data[36:], 64)
			return data
		}(),
		"oversized load commands": func() []byte {
			data := machOWith(loadCommand(machoLoadUUID, uuid))
			binary.LittleEndian.PutUint32(data[20:], machoMaxLoadCommands+1)
			return data
		}(),
	} {
		if got, err := readMachOUUID(bytes.NewReader(data)); err == nil {
			t.Errorf("%s: read uuid %x", name, got)
		}
	}
}
