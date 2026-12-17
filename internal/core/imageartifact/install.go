package imageartifact

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"

	"github.com/alekzonder/tariboy/internal/image"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// ValidateImageArtifact checks the transported image against this host without publishing it.
func (s Service) ValidateImageArtifact(ctx context.Context, artifact modproto.ImageArtifact, body io.Reader) error {
	source, archive, err := readArtifact(ctx, artifact, body)
	if err != nil {
		return err
	}
	_, err = s.validateArtifact(ctx, artifact, source, archive, "invalid")
	return err
}

func readArtifact(ctx context.Context, artifact modproto.ImageArtifact, body io.Reader) (image.Ref, []byte, error) {
	if err := ctx.Err(); err != nil {
		return image.Ref{}, nil, err
	}
	source, err := image.ParseRef(artifact.Ref)
	if err != nil || image.IsReserved(source) {
		return image.Ref{}, nil, errors.New("image portable: invalid image ref")
	}
	if artifact.Size <= 0 || artifact.Size > image.MaxPortableImageCompressed {
		return image.Ref{}, nil, errors.New("image portable: invalid archive size")
	}
	archive, err := io.ReadAll(io.LimitReader(body, artifact.Size+1))
	if err != nil {
		return image.Ref{}, nil, fmt.Errorf("image portable: read runnable artifact: %w", err)
	}
	if int64(len(archive)) != artifact.Size {
		return image.Ref{}, nil, errors.New("image portable: archive size mismatch")
	}
	if artifactSHA256(archive) != artifact.SHA256 {
		return image.Ref{}, nil, errors.New("image portable: archive sha256 mismatch")
	}
	return source, archive, ctx.Err()
}

func (s Service) validateArtifact(ctx context.Context, artifact modproto.ImageArtifact, source image.Ref, archive []byte, reason string) (image.Manifest, error) {
	if err := ctx.Err(); err != nil {
		return image.Manifest{}, err
	}
	manifest, err := image.ValidatePortableArchiveContract(archive, source, s.ExternalCapabilities)
	if err != nil {
		return image.Manifest{}, fmt.Errorf("image portable: %s runnable artifact: %w", reason, err)
	}
	if manifest.Digest != artifact.Digest {
		return image.Manifest{}, errors.New("image portable: image digest mismatch")
	}
	if artifact.Capabilities == nil || !slices.Equal(capabilityNames(manifest), artifact.Capabilities) {
		return image.Manifest{}, errors.New("image portable: capability metadata mismatch")
	}
	return manifest, ctx.Err()
}

// InstallImageArtifact publishes to target, defaulting to the original ref.
// Read the entire stream before locking so a slow sender cannot stall a build.
func (s Service) InstallImageArtifact(ctx context.Context, artifact modproto.ImageArtifact, target string, body io.Reader) (modproto.ImageInstallResult, error) {
	source, archive, err := readArtifact(ctx, artifact, body)
	if err != nil {
		return modproto.ImageInstallResult{}, err
	}
	dest := source
	if target != "" {
		dest, err = image.ParseRef(target)
		if err != nil || image.IsReserved(dest) {
			return modproto.ImageInstallResult{}, errors.New("image portable: invalid target ref")
		}
	}
	unlock, err := s.Images.LockRef(dest.Name)
	if err != nil {
		return modproto.ImageInstallResult{}, err
	}
	defer unlock()
	candidate, err := s.validateArtifact(ctx, artifact, source, archive, "incompatible")
	if err != nil {
		return modproto.ImageInstallResult{}, err
	}
	if dest.Name != source.Name {
		archive, candidate, err = image.RetagArchiveBytes(source, dest, archive)
		if err != nil {
			return modproto.ImageInstallResult{}, err
		}
	}
	return s.publish(ctx, dest, candidate, archive)
}

// publish runs under the destination name lock. The store may select an
// equivalent version under an existing ID instead of the candidate's ID.
func (s Service) publish(ctx context.Context, dest image.Ref, candidate image.Manifest, archive []byte) (modproto.ImageInstallResult, error) {
	previous := ""
	if s.Images.Exists(dest) {
		current, err := s.Images.Inspect(dest)
		if err != nil {
			return modproto.ImageInstallResult{}, err
		}
		previous = current.Digest
		// A version-derived ID alone cannot establish content equality.
		if previous == candidate.Digest && previous != image.RefID(dest.Name, candidate.ImageVersion) {
			return modproto.ImageInstallResult{Ref: dest.String(), Digest: previous, Reused: true}, nil
		}
	} else if s.Provenance.DB != nil {
		if err := ctx.Err(); err != nil {
			return modproto.ImageInstallResult{}, err
		}
		if err := s.Provenance.Delete(dest.String()); err != nil {
			return modproto.ImageInstallResult{}, err
		}
	}
	if err := ctx.Err(); err != nil {
		return modproto.ImageInstallResult{}, err
	}
	published, err := s.Images.InstallArchive(dest, archive)
	if err != nil {
		return modproto.ImageInstallResult{}, err
	}
	return modproto.ImageInstallResult{Ref: dest.String(), Digest: published.Digest, Reused: previous == published.Digest}, nil
}
