package release

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

type asset struct {
	Name string
	Size int
}

func Extract(v, dir, dest string) error {
	platform, err := platformFor(v)
	if err != nil {
		return err
	}
	raw, err := readAsset(dir, "SHA256SUMS", maxMetadata)
	if err != nil {
		return err
	}
	sums := map[string]string{}
	for line := range strings.Lines(string(raw)) {
		fields := strings.Fields(line)
		if len(fields) != 2 || !digest.MatchString(fields[0]) || sums[fields[1]] != "" {
			return fmt.Errorf("invalid SHA256SUMS entry")
		}
		sums[fields[1]] = fields[0]
	}
	if len(sums) != 4 || sums["install.sh"] == "" || sums["release.json"] == "" || sums[archiveName(v, "linux-x86_64")] == "" || sums[archiveName(v, "linux-aarch64")] == "" {
		return fmt.Errorf("unexpected SHA256SUMS contents")
	}
	data, err := readAsset(dir, "release.json", maxMetadata)
	if err != nil {
		return err
	}
	if fmt.Sprintf("%x", sha256.Sum256(data)) != sums["release.json"] {
		return fmt.Errorf("release.json checksum mismatch")
	}
	a, err := parseManifest(data, v, platform)
	if err != nil {
		return err
	}
	data, err = readAsset(dir, a.Name, a.Size)
	if err != nil {
		return err
	}
	if len(data) != a.Size || fmt.Sprintf("%x", sha256.Sum256(data)) != sums[a.Name] {
		return fmt.Errorf("%s size or checksum mismatch", a.Name)
	}
	return unpack(bytes.NewReader(data), dest)
}

var digest = regexp.MustCompile(`^[a-f0-9]{64}$`)
var commit = regexp.MustCompile(`^[a-f0-9]{40}$`)

func parseManifest(data []byte, v, platform string) (asset, error) {
	var m struct {
		Channel, Version, Tag, Commit string
		Format                        int
		Archives                      map[string]asset
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return asset{}, err
	}
	if m.Channel != "next" || m.Version != v || m.Tag != "next-v"+v || !commit.MatchString(m.Commit) || m.Format != 1 || len(m.Archives) != 2 {
		return asset{}, fmt.Errorf("invalid next-v%s release manifest", v)
	}
	for _, p := range []string{"linux-x86_64", "linux-aarch64"} {
		a := m.Archives[p]
		if a.Name != archiveName(v, p) || a.Size <= 0 || a.Size > maxArchive {
			return asset{}, fmt.Errorf("invalid %s release asset", p)
		}
	}
	return m.Archives[platform], nil
}

func readAsset(dir, name string, limit int) ([]byte, error) {
	path := filepath.Join(dir, name)
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > int64(limit) {
		return nil, fmt.Errorf("invalid release file %s", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return bounded(f, limit)
}

func unpack(src io.Reader, dest string) error {
	z, err := gzip.NewReader(src)
	if err != nil {
		return err
	}
	defer z.Close()
	expanded := &io.LimitedReader{R: z, N: 512 << 20}
	tr := tar.NewReader(expanded)
	count := 0
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if !slices.Contains(Programs[:], h.Name) || h.Typeflag != tar.TypeReg || h.Mode&0111 == 0 || h.Size <= 0 || h.Size > expanded.N {
			return fmt.Errorf("unexpected release member %q", h.Name)
		}
		if err := writeNew(filepath.Join(dest, h.Name), 0755, tr); err != nil {
			return err
		}
		count++
	}
	// Read through the gzip checksum, allowing only zero padding after the tar.
	var buf [32768]byte
	for {
		n, err := expanded.Read(buf[:])
		if len(bytes.Trim(buf[:n], "\x00")) != 0 {
			return fmt.Errorf("trailing release data")
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}
	if expanded.N == 0 || count != len(Programs) {
		return fmt.Errorf("incomplete or oversized release")
	}
	return nil
}
