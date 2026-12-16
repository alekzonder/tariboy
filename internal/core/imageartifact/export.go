package imageartifact

import (
	"bytes"
	"context"
	"io"
	"os"

	"github.com/alekzonder/tariboy/internal/image"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// OpenImageArtifact captures one generation of refText. The caller owns the
// returned stream and can read it independently of later tag changes.
func (s Service) OpenImageArtifact(ctx context.Context, refText string) (modproto.ImageArtifact, io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return modproto.ImageArtifact{}, nil, err
	}
	ref, err := image.ParseRef(refText)
	if err != nil {
		return modproto.ImageArtifact{}, nil, err
	}
	body, err := s.snapshot(ctx, ref)
	if err != nil {
		return modproto.ImageArtifact{}, nil, err
	}
	if err := ctx.Err(); err != nil {
		return modproto.ImageArtifact{}, nil, err
	}
	manifest, err := image.ValidatePortableArchive(body, ref)
	if err != nil {
		return modproto.ImageArtifact{}, nil, err
	}
	artifact := modproto.ImageArtifact{
		Ref:          ref.String(),
		Digest:       manifest.Digest,
		SHA256:       artifactSHA256(body),
		Size:         int64(len(body)),
		Capabilities: capabilityNames(manifest),
	}
	if err := ctx.Err(); err != nil {
		return modproto.ImageArtifact{}, nil, err
	}
	return artifact, io.NopCloser(bytes.NewReader(body)), nil
}

func (s Service) snapshot(ctx context.Context, ref image.Ref) ([]byte, error) {
	unlock, err := s.Images.LockRef(ref.Name)
	if err != nil {
		return nil, err
	}
	defer unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	path, err := s.Images.ArchivePath(ref)
	if err != nil {
		return nil, err
	}
	archive, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer archive.Close()
	// Preserve one extra byte so ValidatePortableArchive rejects oversize input.
	return io.ReadAll(io.LimitReader(archive, image.MaxPortableImageCompressed+1))
}
