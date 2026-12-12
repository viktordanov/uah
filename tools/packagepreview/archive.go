package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"debug/buildinfo"
	"debug/elf"
	"debug/macho"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

// These are the four triples and their Go build targets in
// scripts/package-release.sh. Every lookup is by triple, never file order.
const (
	darwin     = "darwin"
	arm64      = "arm64"
	amd64      = "amd64"
	macArm     = "aarch64-apple-darwin"
	macIntel   = "x86_64-apple-darwin"
	linuxArm   = "aarch64-unknown-linux-gnu"
	linuxIntel = "x86_64-unknown-linux-gnu"
)

type platform struct{ triple, goos, arch string }

var targets = []platform{
	{macArm, darwin, arm64},
	{macIntel, darwin, amd64},
	{linuxArm, "linux", arm64},
	{linuxIntel, "linux", amd64},
}

func assetName(tag, triple string) string {
	return "uah-" + tag[1:] + "-" + triple + ".tar.gz"
}

type checksums map[string]string

func regularFile(name string, maxBytes int64) ([]byte, error) {
	info, err := os.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxBytes {
		return nil, fmt.Errorf("%s must be a non-empty regular file of at most %d bytes", name, maxBytes)
	}
	f, err := os.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	current, err := f.Stat()
	if err != nil || !os.SameFile(info, current) {
		return nil, fmt.Errorf("file changed while opening %s", name)
	}
	data := make([]byte, info.Size())
	if _, err := io.ReadFull(f, data); err != nil {
		return nil, fmt.Errorf("read %s: %w", name, err)
	}
	if _, err := f.Read(make([]byte, 1)); err != io.EOF {
		return nil, fmt.Errorf("file changed while reading %s", name)
	}

	return data, nil
}

func verifyAssets(dir string, r release) (checksums, error) {
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	expected := map[string]bool{}
	for _, p := range targets {
		name := assetName(r.tag, p.triple)
		expected[name], expected[name+".sha256"] = true, true
	}
	for _, entry := range files {
		if !expected[entry.Name()] {
			return nil, fmt.Errorf("unexpected release file %q", entry.Name())
		}
	}
	hashes := checksums{}
	for _, p := range targets {
		name := assetName(r.tag, p.triple)
		sum, err := verifyPair(dir, name, r, p)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		hashes[p.triple] = sum
	}

	return hashes, nil
}

func verifyPair(dir, name string, r release, p platform) (string, error) {
	path := filepath.Join(dir, name)
	sidecar, err := regularFile(path+".sha256", 256)
	if err != nil {
		return "", err
	}
	archive, err := regularFile(path, 64<<20)
	if err != nil {
		return "", err
	}
	sum := fmt.Sprintf("%x", sha256.Sum256(archive))
	if string(sidecar) != sum+"  "+name+"\n" {
		return "", errors.New("SHA-256 or exact sidecar filename does not match")
	}
	if err := checkArchive(archive, r, p); err != nil {
		return "", err
	}

	return sum, nil
}

// checkArchive reads one gzip stream, including its CRC and tar padding.
// Neither tar paths nor release executables are materialized on disk.
func checkArchive(data []byte, r release, p platform) error {
	raw := bytes.NewReader(data)
	gz, err := gzip.NewReader(raw)
	if err != nil {
		return err
	}
	defer gz.Close()
	gz.Multistream(false)
	stream := &io.LimitedReader{R: gz, N: 128 << 20}
	tr := tar.NewReader(stream)
	dir := "uah-" + r.tag[1:] + "-" + p.triple + "/"
	seen := map[string]bool{}
	for {
		before := stream.N
		h, err := tr.Next()
		if err == io.EOF {
			// tar.Reader accepts a file that ends without the two zero blocks.
			if before-stream.N < 2*512 {
				return errors.New("missing tar end marker")
			}
			break
		}
		if err != nil {
			return err
		}
		if seen[h.Name] {
			return fmt.Errorf("duplicate archive member %q", h.Name)
		}
		seen[h.Name] = true
		if err := checkMember(tr, h, dir, r, p); err != nil {
			return fmt.Errorf("%s: %w", h.Name, err)
		}
	}
	if len(seen) != len(r.docs)+2 {
		return errors.New("incomplete archive, expected the versioned directory, uah and three license documents")
	}
	const paddingLimit = 64 << 10
	padding, err := io.ReadAll(io.LimitReader(stream, paddingLimit+1))
	if err != nil || stream.N == 0 || len(padding) > paddingLimit || len(bytes.Trim(padding, "\x00")) > 0 || raw.Len() != 0 {
		return errors.New("invalid or trailing archive data")
	}

	return nil
}

func checkMember(tr *tar.Reader, h *tar.Header, dir string, r release, p platform) error {
	if h.Name == dir && h.Typeflag == tar.TypeDir && h.Mode == 0o755 && h.Size == 0 {
		return nil
	}
	if h.Typeflag != tar.TypeReg || h.Size <= 0 || h.Size > 128<<20 {
		return errors.New("expected a non-empty regular archive member")
	}
	if h.Name == dir+"uah" && h.Mode == 0o755 {
		data := make([]byte, h.Size)
		if _, err := io.ReadFull(tr, data); err != nil {
			return err
		}

		return executable(data, r.tag, p)
	}
	for name, want := range r.docs {
		if h.Name == dir+name && h.Mode == 0o644 && h.Size == int64(len(want)) {
			got, err := io.ReadAll(tr)
			if err != nil || !bytes.Equal(got, want) {
				return fmt.Errorf("does not match %s's %s", r.tag, name)
			}

			return nil
		}
	}

	return errors.New("unexpected archive path, size or permissions")
}

func executable(data []byte, tag string, p platform) error {
	reader := bytes.NewReader(data)
	if !matchesRelease(data, p, tag) {
		return fmt.Errorf("expected a 64-bit executable for %s at %s", p.triple, tag)
	}
	info, err := buildinfo.Read(reader)
	if err != nil || info.Path != project+"/cmd/uah" || info.Main.Path != project {
		return errors.New("missing or wrong uah Go build information")
	}
	settings := map[string]string{}
	for _, s := range info.Settings {
		settings[s.Key] = s.Value
	}
	if settings["GOOS"] != p.goos || settings["GOARCH"] != p.arch || settings["CGO_ENABLED"] != "0" {
		return fmt.Errorf("build targets do not match %s", p.triple)
	}

	return nil
}

func matchesRelease(data []byte, p platform, tag string) bool {
	reader := bytes.NewReader(data)
	if p.goos == darwin {
		f, err := macho.NewFile(reader)
		cpu := map[string]macho.Cpu{arm64: macho.CpuArm64, amd64: macho.CpuAmd64}
		if err != nil || f.Magic != macho.Magic64 || f.Type != macho.TypeExec || f.Cpu != cpu[p.arch] {
			return false
		}
		ro, rw := f.Section("__rodata"), f.Section("__data")

		return ro != nil && rw != nil && linkedVersion(tag, ro.Addr, section(data, uint64(ro.Offset), ro.Size), section(data, uint64(rw.Offset), rw.Size))
	}
	f, err := elf.NewFile(reader)
	machine := map[string]elf.Machine{arm64: elf.EM_AARCH64, amd64: elf.EM_X86_64}
	if err != nil || f.Class != elf.ELFCLASS64 || f.Type != elf.ET_EXEC || f.Machine != machine[p.arch] {
		return false
	}
	ro, rw := f.Section(".rodata"), f.Section(".data")

	return ro != nil && rw != nil && linkedVersion(tag, ro.Addr, section(data, ro.Offset, ro.Size), section(data, rw.Offset, rw.Size))
}

func section(data []byte, offset, size uint64) []byte {
	n := uint64(len(data))
	if offset > n || size > n-offset {
		return nil
	}

	return data[offset : offset+size]
}

// The release uses -trimpath, so the build settings omit -ldflags.
// For these four 64-bit Go targets, -X main.version links a string
// header in writable data to a NUL-terminated value in read-only data.
// A tag pasted onto the end of a different binary is insufficient.
func linkedVersion(tag string, addr uint64, ro, rw []byte) bool {
	// Several strings can end in the same version. Follow each potential
	// header of the right length rather than picking the first text match.
	value := []byte(tag + "\x00")
	size := binary.LittleEndian.AppendUint64(nil, uint64(len(tag)))
	for len(rw) >= 16 {
		i := bytes.Index(rw[8:], size)
		if i < 0 {
			return false
		}
		ptr := binary.LittleEndian.Uint64(rw[i:])
		if ptr >= addr && ptr-addr < uint64(len(ro)) && bytes.HasPrefix(ro[ptr-addr:], value) {
			return true
		}
		rw = rw[i+1:]
	}

	return false
}
