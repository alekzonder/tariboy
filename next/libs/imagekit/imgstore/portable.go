package imgstore

import (
	"archive/tar"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"

	"github.com/alekzonder/tariboy/next/libs/imagekit/archive"
	"github.com/alekzonder/tariboy/next/libs/imagekit/paths"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/types"
)

const refName = "org.opencontainers.image.ref.name"

// Export writes a single tagged OCI image layout as a tar stream.
func (s Store) Export(ref Ref, w io.Writer) error {
	img, err := s.Open(ref)
	if err != nil {
		return err
	}
	d := img.Manifest.Digest
	raw, err := s.readBlob(d, maxMetadata)
	if err != nil {
		return err
	}
	var m v1.Manifest
	if err = decodeManifest(raw, &m); err != nil {
		return err
	}
	desc := v1.Descriptor{Digest: hash(raw), Size: int64(len(raw)), MediaType: m.MediaType, Annotations: map[string]string{refName: ref.String()}}
	idx, err := json.Marshal(v1.IndexManifest{SchemaVersion: 2, MediaType: types.OCIImageIndex, Manifests: []v1.Descriptor{desc}})
	if err != nil {
		return err
	}
	tw := tar.NewWriter(w)
	write := func(name string, b []byte) error {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0600, Size: int64(len(b))}); err != nil {
			return err
		}
		_, err := tw.Write(b)
		return err
	}
	if err = write("oci-layout", []byte(`{"imageLayoutVersion":"1.0.0"}`)); err != nil {
		return err
	}
	if err = write("index.json", idx); err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, obj := range append([]v1.Descriptor{desc, m.Config}, m.Layers...) {
		if seen[obj.Digest.Hex] {
			continue
		}
		seen[obj.Digest.Hex] = true
		b, err := s.readBlob(obj.Digest.Hex, obj.Size)
		if err != nil {
			return err
		}
		if err = write("blobs/sha256/"+obj.Digest.Hex, b); err != nil {
			return err
		}
	}
	return tw.Close()
}

func readLayout(r io.Reader) (map[string][]byte, error) {
	tr := tar.NewReader(io.LimitReader(r, maxCompressed+8<<20))
	files := map[string][]byte{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return files, nil
		}
		if err != nil {
			return nil, err
		}
		d, blob := strings.CutPrefix(h.Name, "blobs/sha256/")
		if h.Typeflag != tar.TypeReg || h.Size > maxCompressed || len(files) >= 68 || files[h.Name] != nil || (!blob && h.Name != "index.json" && h.Name != "oci-layout") {
			return nil, errors.New("invalid OCI layout entry")
		}
		body, err := io.ReadAll(tr)
		if err != nil {
			return nil, err
		}
		if blob && hash(body).Hex != d {
			return nil, errors.New("invalid OCI blob digest")
		}
		files[h.Name] = body
	}
}

func (s Store) Import(r io.Reader, force bool) (archive.Image, error) {
	if err := paths.CheckImagesDir(s.Dir); err != nil {
		return archive.Image{}, err
	}
	files, err := readLayout(r)
	if err != nil {
		return archive.Image{}, err
	}
	var layout struct{ ImageLayoutVersion string }
	var idx v1.IndexManifest
	if json.Unmarshal(files["oci-layout"], &layout) != nil || layout.ImageLayoutVersion != "1.0.0" || json.Unmarshal(files["index.json"], &idx) != nil || idx.SchemaVersion != 2 || len(idx.Manifests) != 1 {
		return archive.Image{}, errors.New("expected a single OCI image")
	}
	desc := idx.Manifests[0]
	ref, err := ParseRef(desc.Annotations[refName])
	if err != nil {
		return archive.Image{}, err
	}
	var m v1.Manifest
	if err = decodeManifest(files["blobs/sha256/"+desc.Digest.Hex], &m); err != nil {
		return archive.Image{}, err
	}
	for _, obj := range append([]v1.Descriptor{desc, m.Config}, m.Layers...) {
		b := files["blobs/sha256/"+obj.Digest.Hex]
		if b == nil || int64(len(b)) != obj.Size || hash(b) != obj.Digest {
			return archive.Image{}, errors.New("missing or invalid OCI blob")
		}
		if _, err = s.put(b, obj.MediaType); err != nil {
			return archive.Image{}, err
		}
	}
	return s.install(context.Background(), ref.Name, desc.Digest.Hex, []string{ref.Tag}, force)
}
