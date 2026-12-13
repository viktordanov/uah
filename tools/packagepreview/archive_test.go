package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"debug/elf"
	"debug/macho"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Tiny non-runnable images exercise the real ELF, Mach-O, and Go
// build-info readers without four cross-compiles or a network dependency.
func testImage(t *testing.T, p platform, tag string) []byte {
	t.Helper()
	data := make([]byte, 32)
	copy(data, "\xff Go buildinf:\x08\x02")
	metadata := "path\tgithub.com/viktordanov/uah/cmd/uah\nmod\tgithub.com/viktordanov/uah\t(devel)\t\n" +
		"build\tCGO_ENABLED=0\nbuild\tGOOS=" + p.goos + "\nbuild\tGOARCH=" + p.arch + "\n"
	frame := strings.Repeat("\x00", 16)
	for _, s := range []string{"go1.27.4", frame + metadata + frame} {
		data = binary.AppendUvarint(data, uint64(len(s)))
		data = append(data, s...)
	}
	infoSize := uint64(len(data))
	data = append(data, tag+"\x00"...)
	roSize := uint64(len(data)) - infoSize
	const addr, offset = 4096, 512
	data = binary.LittleEndian.AppendUint64(data, addr+infoSize)
	data = binary.LittleEndian.AppendUint64(data, uint64(len(tag)))
	var buf bytes.Buffer
	write := func(v any) { require.NoError(t, binary.Write(&buf, binary.LittleEndian, v)) }
	size := uint64(len(data))

	if p.goos == "darwin" {
		cpu := macho.CpuArm64
		if p.arch == "amd64" {
			cpu = macho.CpuAmd64
		}
		write(macho.FileHeader{Magic: macho.Magic64, Cpu: cpu, Type: macho.TypeExec, Ncmd: 1, Cmdsz: 312})
		write(uint32(0)) // alignment after the 64-bit header
		seg := macho.Segment64{Cmd: macho.LoadCmdSegment64, Len: 312, Addr: addr, Memsz: size, Offset: offset, Filesz: size, Prot: 3, Maxprot: 3, Nsect: 3}
		copy(seg.Name[:], "__DATA")
		write(seg)
		add := func(name string, start, n uint64) {
			section := macho.Section64{Addr: addr + start, Offset: offset + uint32(start), Size: n, Seg: seg.Name}
			copy(section.Name[:], name)
			write(section)
		}
		add("__go_buildinfo", 0, infoSize)
		add("__rodata", infoSize, roSize)
		add("__data", infoSize+roSize, 16)
	} else {
		machine := elf.EM_AARCH64
		if p.arch == "amd64" {
			machine = elf.EM_X86_64
		}
		h := elf.Header64{Type: uint16(elf.ET_EXEC), Machine: uint16(machine), Version: 1, Entry: addr, Phoff: 64, Shoff: 120, Ehsize: 64, Phentsize: 56, Phnum: 1, Shentsize: 64, Shnum: 5, Shstrndx: 1}
		copy(h.Ident[:], "\x7fELF\x02\x01\x01")
		write(h)
		write(elf.Prog64{Type: uint32(elf.PT_LOAD), Flags: uint32(elf.PF_R | elf.PF_W), Off: offset, Vaddr: addr, Filesz: size, Memsz: size, Align: 16})
		names := "\x00.shstrtab\x00.go.buildinfo\x00.rodata\x00.data\x00"
		write(elf.Section64{})
		write(elf.Section64{Name: 1, Type: uint32(elf.SHT_STRTAB), Off: 440, Size: uint64(len(names)), Addralign: 1})
		add := func(name string, start, n uint64) {
			write(elf.Section64{Name: uint32(strings.Index(names, name)), Type: uint32(elf.SHT_PROGBITS), Addr: addr + start, Off: offset + start, Size: n, Addralign: 1})
		}
		add(".go.buildinfo", 0, infoSize)
		add(".rodata", infoSize, roSize)
		add(".data", infoSize+roSize, 16)
		buf.WriteString(names)
	}
	buf.Write(make([]byte, offset-buf.Len()))
	buf.Write(data)

	return buf.Bytes()
}

func testRelease() release {
	return release{tag: "v1.10.0", previous: "v1.9.9", notes: "editable notes\n", docs: map[string][]byte{
		"LICENSE": []byte("LICENSE\n"), "NOTICE": []byte("NOTICE\n"), "THIRD_PARTY_NOTICES.md": []byte("third party notices\n"),
	}}
}

type member struct {
	name string
	mode int64
	kind byte
	body []byte
}

func members(t *testing.T, p platform) []member {
	t.Helper()
	dir := "uah-1.10.0-" + p.triple + "/"

	return []member{
		{dir, 0o755, tar.TypeDir, nil},
		{dir + "LICENSE", 0o644, tar.TypeReg, []byte("LICENSE\n")},
		{dir + "NOTICE", 0o644, tar.TypeReg, []byte("NOTICE\n")},
		{dir + "THIRD_PARTY_NOTICES.md", 0o644, tar.TypeReg, []byte("third party notices\n")},
		{dir + "uah", 0o755, tar.TypeReg, testImage(t, p, "v1.10.0")},
	}
}

func pack(t *testing.T, files []member) []byte {
	t.Helper()
	var data bytes.Buffer
	gz := gzip.NewWriter(&data)
	tw := tar.NewWriter(gz)
	for _, m := range files {
		h := &tar.Header{Name: m.name, Mode: m.mode, Typeflag: m.kind, Size: int64(len(m.body)), Format: tar.FormatGNU}
		if m.kind == tar.TypeSymlink {
			h.Linkname = "../../untrusted"
		}
		require.NoError(t, tw.WriteHeader(h))
		_, err := tw.Write(m.body)
		require.NoError(t, err)
	}
	require.NoError(t, tw.Close())
	require.NoError(t, gz.Close())

	return data.Bytes()
}

func writePair(t *testing.T, dir, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(dir, name)
	sum := fmt.Sprintf("%x", sha256.Sum256(data))
	require.NoError(t, os.WriteFile(path, data, 0o600))
	require.NoError(t, os.WriteFile(path+".sha256", []byte(sum+"  "+name+"\n"), 0o600))

	return sum
}

// All these bad archives have a matching SHA-256 for the expected name.
// Changing the sidecar along with the payload cannot defeat these checks.
func TestPackagePreview_IndependentArchiveChecks(t *testing.T) {
	p := targets[0]
	r := testRelease()
	name := "uah-1.10.0-aarch64-apple-darwin.tar.gz"
	for _, tc := range []struct {
		label string
		bad   func([]member) []member
	}{
		{"missing notice", func(m []member) []member { return append(m[:2], m[3:]...) }},
		{"missing third party notices", func(m []member) []member { return append(m[:3], m[4:]...) }},
		{"missing executable", func(m []member) []member { return m[:4] }},
		{"different license", func(m []member) []member { m[1].body = []byte("INVALID\n"); return m }},
		{"wrong executable mode", func(m []member) []member { m[4].mode = 0o644; return m }},
		{"duplicate", func(m []member) []member { return append(m, m[2]) }},
		{"unexpected member", func(m []member) []member { m[2].name += ".txt"; return m }},
		{"traversal", func(m []member) []member { m[2].name = "../NOTICE"; return m }},
		{"symlink", func(m []member) []member { m[2].kind, m[2].body = tar.TypeSymlink, nil; return m }},
		{"wrong release directory", func(m []member) []member { m[0].name = "uah-1.9.9-aarch64-apple-darwin/"; return m }},
		{"wrong CPU", func(m []member) []member { m[4].body = testImage(t, targets[1], r.tag); return m }},
		{"wrong operating system", func(m []member) []member { m[4].body = testImage(t, targets[2], r.tag); return m }},
		{"wrong build metadata", func(m []member) []member {
			m[4].body = bytes.ReplaceAll(m[4].body, []byte("arm64"), []byte("amd64"))
			return m
		}},
		{"other program", func(m []member) []member {
			m[4].body = bytes.ReplaceAll(m[4].body, []byte("cmd/uah"), []byte("cmd/fun"))
			return m
		}},
		{"wrong linked version", func(m []member) []member { m[4].body = testImage(t, p, "v1.20.2"); return m }},
		{"appended tag", func(m []member) []member { m[4].body = append(testImage(t, p, "v1.20.2"), r.tag+"\x00"...); return m }},
		{"unreferenced tag", func(m []member) []member { m[4].body[len(m[4].body)-1] ^= 1; return m }},
	} {
		t.Run(tc.label, func(t *testing.T) {
			dir := t.TempDir()
			writePair(t, dir, name, pack(t, tc.bad(members(t, p))))
			_, err := verifyPair(dir, name, r, p)
			require.Error(t, err)
		})
	}
	good := pack(t, members(t, p))
	require.NoError(t, checkArchive(good, r, p))
	assert.Error(t, checkArchive(append(good, good...), r, p))
	assert.Error(t, checkArchive(good[:len(good)-2], r, p))
	good[len(good)-8] ^= 0xff
	assert.Error(t, checkArchive(good, r, p))
}

func TestLinkedVersionFindsTheReferencedCopy(t *testing.T) {
	const tag = "v1.21.0"
	const addr = 4096
	prefix := "module@" + tag + "\x00"
	data := []byte(prefix + tag + "\x00")
	header := func(ptr uint64) []byte {
		h := binary.LittleEndian.AppendUint64(nil, ptr)

		return binary.LittleEndian.AppendUint64(h, uint64(len(tag)))
	}
	require.False(t, linkedVersion(tag, addr, data, header(addr-1)))
	require.False(t, linkedVersion(tag, addr, data, header(^uint64(0))))
	refs := append(header(addr), header(addr+uint64(len(prefix)))...)
	require.True(t, linkedVersion(tag, addr, data, refs))
}
