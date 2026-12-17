// Package imageportable imports and exports runnable image artifacts. Source
// directories and local provenance are deliberately outside this format.
package imageportable

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"

	"github.com/alekzonder/tariboy/internal/portablearchive"
	"github.com/alekzonder/tariboy/internal/safefs"
	"github.com/alekzonder/tariboy/internal/tidy"
	"github.com/alekzonder/tariboy/internal/version"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// Artifacts owns the runnable format, compatibility checks and publication.
// The caller closes the export stream and owns both import readers.
type Artifacts interface {
	OpenImageArtifact(context.Context, string) (modproto.ImageArtifact, io.ReadCloser, error)
	ValidateImageArtifact(context.Context, modproto.ImageArtifact, io.Reader) error
	InstallImageArtifact(context.Context, modproto.ImageArtifact, string, io.Reader) (modproto.ImageInstallResult, error)
}

// Service owns portable envelopes and staged imports under StagingRoot.
type Service struct {
	StagingRoot string
	Artifacts   Artifacts
}

type metadata struct {
	Ref             string   `json:"ref"`
	Digest          string   `json:"digest"`
	ProducerVersion string   `json:"producer_version"`
	Capabilities    []string `json:"capabilities"`
}

type Preview struct {
	ImportID string `json:"import_id"`
	Ref      string `json:"ref"`
	Digest   string `json:"digest"`
}

type Result = modproto.ImageInstallResult

type stagedPreview struct {
	ImportID string                 `json:"import_id"`
	Artifact modproto.ImageArtifact `json:"artifact"`
}

const imageFile = "image.tar.gz"

func (s Service) prepare(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.StagingRoot == "" {
		return errors.New("image portable: staging root unavailable")
	}
	if s.Artifacts == nil {
		return errors.New("image portable: artifacts unavailable")
	}
	return os.MkdirAll(s.StagingRoot, 0o700)
}

func (s Service) Export(ctx context.Context, refText string, w io.Writer) error {
	if err := s.prepare(ctx); err != nil {
		return err
	}
	temp, err := os.MkdirTemp(s.StagingRoot, ".export-")
	if err != nil {
		return err
	}
	defer tidy.RemoveAll(nil, temp)

	artifact, body, err := s.Artifacts.OpenImageArtifact(ctx, refText)
	if err != nil {
		if body != nil {
			body.Close()
		}
		return err
	}
	if body == nil {
		return errors.New("image portable: missing artifact stream")
	}
	writeErr := writeArtifact(filepath.Join(temp, imageFile), artifact, body)
	closeErr := body.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	meta, err := json.Marshal(metadata{
		Ref: artifact.Ref, Digest: artifact.Digest,
		ProducerVersion: version.Version, Capabilities: artifact.Capabilities,
	})
	if err != nil {
		return err
	}
	file := portablearchive.File{Path: imageFile, Size: artifact.Size, SHA256: artifact.SHA256}
	return portablearchive.Write(w, temp, portablearchive.Manifest{
		Format: "tariboy-portable", Version: 1, Kind: "image-artifact",
		Files: []portablearchive.File{file}, Metadata: meta,
	}, []string{imageFile})
}

// Verify the whole stream before writing the first byte of the envelope.
func writeArtifact(path string, artifact modproto.ImageArtifact, body io.Reader) error {
	if artifact.Size <= 0 || artifact.Size > portablearchive.DefaultLimits().MaxCompressedBytes {
		return errors.New("image portable: invalid archive size")
	}
	out, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	sum := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(out, sum), io.LimitReader(body, artifact.Size+1))
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	if n != artifact.Size || hex.EncodeToString(sum.Sum(nil)) != artifact.SHA256 {
		return errors.New("image portable: artifact stream mismatch")
	}
	return nil
}

func (s Service) Preview(ctx context.Context, r io.Reader, compressedSize int64) (Preview, error) {
	if err := s.prepare(ctx); err != nil {
		return Preview{}, err
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return Preview{}, err
	}
	id := hex.EncodeToString(random[:])
	dest := filepath.Join(s.StagingRoot, id)
	manifest, err := portablearchive.Stage(r, compressedSize, dest, portablearchive.DefaultLimits())
	if err != nil {
		return Preview{}, err
	}
	remove := true
	defer func() {
		if remove {
			tidy.RemoveAll(nil, dest)
		}
	}()
	artifact, err := decodeArtifact(manifest)
	if err != nil {
		return Preview{}, err
	}
	body, err := os.Open(filepath.Join(dest, imageFile))
	if err != nil {
		return Preview{}, err
	}
	defer body.Close()
	if err := s.Artifacts.ValidateImageArtifact(ctx, artifact, body); err != nil {
		return Preview{}, err
	}
	data, err := json.Marshal(stagedPreview{ImportID: id, Artifact: artifact})
	if err != nil {
		return Preview{}, err
	}
	if err := os.WriteFile(filepath.Join(dest, ".preview.json"), data, 0o600); err != nil {
		return Preview{}, err
	}
	remove = false
	return Preview{ImportID: id, Ref: artifact.Ref, Digest: artifact.Digest}, nil
}

func decodeArtifact(manifest portablearchive.Manifest) (modproto.ImageArtifact, error) {
	if manifest.Kind != "image-artifact" || len(manifest.Files) != 1 || manifest.Files[0].Path != imageFile {
		return modproto.ImageArtifact{}, errors.New("image portable: archive is not a runnable image artifact")
	}
	var meta metadata
	if err := safefs.DecodeStrictJSON(bytes.NewReader(manifest.Metadata), &meta); errors.Is(err, safefs.ErrTrailingData) {
		return modproto.ImageArtifact{}, errors.New("image portable: invalid metadata")
	} else if err != nil || meta.Ref == "" || meta.Digest == "" || meta.ProducerVersion == "" || meta.Capabilities == nil {
		return modproto.ImageArtifact{}, errors.New("image portable: incomplete metadata")
	}
	file := manifest.Files[0]
	return modproto.ImageArtifact{Ref: meta.Ref, Digest: meta.Digest, Capabilities: meta.Capabilities, Size: file.Size, SHA256: file.SHA256}, nil
}

var importIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

func (s Service) Apply(ctx context.Context, importID, refOverride string) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if s.StagingRoot == "" || s.Artifacts == nil || !importIDPattern.MatchString(importID) {
		return Result{}, errors.New("image portable: invalid apply request")
	}
	root, err := os.OpenRoot(s.StagingRoot)
	if err != nil {
		return Result{}, errors.New("image portable: import preview not found")
	}
	defer root.Close()
	// Claim the ID before publication. A successful install consumes the
	// preview even if cleanup fails or the daemon stops before cleanup.
	claimed := ".applying-" + importID
	if err := root.Rename(importID, claimed); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Result{}, errors.New("image portable: import preview not found")
		}
		return Result{}, fmt.Errorf("image portable: cannot claim import preview: %w", err)
	}
	result, err := s.installPreview(ctx, root, claimed, importID, refOverride)
	if err != nil {
		if restoreErr := root.Rename(claimed, importID); restoreErr != nil {
			return Result{}, fmt.Errorf("%w (cannot restore import preview: %w)", err, restoreErr)
		}
		return Result{}, err
	}
	tidy.Log(nil, "cleanup: remove applied preview", root.RemoveAll(claimed))
	return result, nil
}

func (s Service) installPreview(ctx context.Context, root *os.Root, stage, importID, refOverride string) (Result, error) {
	data, err := root.ReadFile(filepath.Join(stage, ".preview.json"))
	if err != nil {
		return Result{}, errors.New("image portable: import preview not found")
	}
	var preview stagedPreview
	if safefs.DecodeStrictJSON(bytes.NewReader(data), &preview) != nil || preview.ImportID != importID {
		return Result{}, errors.New("image portable: invalid import preview")
	}
	body, err := root.Open(filepath.Join(stage, imageFile))
	if err != nil {
		return Result{}, err
	}
	defer body.Close()
	return s.Artifacts.InstallImageArtifact(ctx, preview.Artifact, refOverride, body)
}
