package modkit

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"

	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

const imageTransferMedia = "application/octet-stream"

// ErrImageInstallUnknown means the caller must check the destination before
// trying again. A lost or invalid reply cannot rule out publication.
var ErrImageInstallUnknown = errors.New("image installation outcome unknown")

// OpenImageArtifact returns a captured runnable archive. The caller must close
// the stream, including when it stops reading early.
func (c *Client) OpenImageArtifact(ctx context.Context, ref string) (modproto.ImageArtifact, io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return modproto.ImageArtifact{}, nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	resp, err := c.postNoRedirect(ctx, "images/export", modproto.ImageExportRequest{Ref: ref})
	if err != nil {
		cancel()
		return modproto.ImageArtifact{}, nil, err
	}
	artifact, err := readImageExport(ctx, resp)
	if err != nil {
		cancel()
		resp.Body.Close()
		return modproto.ImageArtifact{}, nil, err
	}
	return artifact, &imageExportStream{ReadCloser: resp.Body, cancel: cancel}, nil
}

func readImageExport(ctx context.Context, resp *http.Response) (modproto.ImageArtifact, error) {
	if resp.StatusCode != http.StatusOK {
		return modproto.ImageArtifact{}, decodeImageReply(ctx, resp, nil)
	}
	if !imageTransferContent(resp, imageTransferMedia) {
		return modproto.ImageArtifact{}, errors.New("invalid image export content type or encoding")
	}
	artifact, _, err := modproto.ReadImageTransferHeader(resp.Body, resp.ContentLength, false)
	if ctx.Err() != nil {
		return modproto.ImageArtifact{}, ctx.Err()
	}
	return artifact, err
}

type imageExportStream struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (s *imageExportStream) Read(p []byte) (int, error) {
	n, err := s.ReadCloser.Read(p)
	if err != nil {
		s.cancel()
	}
	return n, err
}

func (s *imageExportStream) Close() error {
	s.cancel()
	return s.ReadCloser.Close()
}

// ValidateImageArtifact checks the archive on core. The caller owns body.
func (c *Client) ValidateImageArtifact(ctx context.Context, artifact modproto.ImageArtifact, body io.Reader) error {
	return c.uploadImage(ctx, artifact, nil, body, new(modproto.ImageValidationResult))
}

// InstallImageArtifact uploads and installs once. The caller owns body.
func (c *Client) InstallImageArtifact(ctx context.Context, artifact modproto.ImageArtifact, target string, body io.Reader) (modproto.ImageInstallResult, error) {
	var result modproto.ImageInstallResult
	if err := c.uploadImage(ctx, artifact, &target, body, &result); err != nil {
		return modproto.ImageInstallResult{}, err
	}
	return result, nil
}

func (c *Client) uploadImage(ctx context.Context, artifact modproto.ImageArtifact, target *string, body io.Reader, out any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if body == nil {
		return errors.New("missing image upload")
	}
	header, err := modproto.ImageTransferHeader(artifact, target)
	if err != nil {
		return err
	}
	path := "images/validate"
	if target != nil {
		path = "images/apply"
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	size := int64(len(header)) + artifact.Size
	upload := &imageUpload{reader: io.MultiReader(bytes.NewReader(header), body), left: size}
	resp, err := c.sendBodyNoRedirect(ctx, http.MethodPost, path, imageTransferMedia, upload, size)
	complete := upload.stop()
	if err == nil {
		defer resp.Body.Close()
		err = decodeImageReply(ctx, resp, out)
		if err == nil && !complete {
			err = errors.New("incomplete image upload")
		}
	}
	var refusal *modproto.ServiceError
	if err == nil || target == nil || errors.As(err, &refusal) {
		return err
	}
	// Avoid classifying a possible write as an unreachable core.
	var transport *transportError
	if errors.As(err, &transport) {
		err = transport.err
	}
	return fmt.Errorf("%w: %w", ErrImageInstallUnknown, err)
}

func imageTransferContent(resp *http.Response, media string) bool {
	enc := resp.Header.Values("Content-Encoding")
	return !resp.Uncompressed && (len(enc) == 0 || len(enc) == 1 && strings.EqualFold(enc[0], "identity")) &&
		len(resp.Header.Values("Content-Type")) == 1 && strings.EqualFold(resp.Header.Get("Content-Type"), media)
}

func decodeImageReply(ctx context.Context, resp *http.Response, out any) error {
	if resp.StatusCode != http.StatusOK && (resp.StatusCode < 400 || resp.StatusCode > 599) {
		return fmt.Errorf("unexpected image transfer status %d", resp.StatusCode)
	}
	if !imageTransferContent(resp, "application/json") {
		return errors.New("invalid image response content type or encoding")
	}
	return decodeServiceReply(ctx, resp, out)
}

// RoundTrip can return while its writer is still reading the request. Stop
// waits for an in-flight file read and detaches the caller's reader.
type imageUpload struct {
	mu     sync.Mutex
	reader io.Reader
	left   int64
}

func (u *imageUpload) stop() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.reader = nil
	return u.left == 0
}

func (u *imageUpload) Read(p []byte) (int, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.left == 0 {
		return 0, io.EOF
	}
	if u.reader == nil {
		return 0, io.ErrClosedPipe
	}
	n, err := u.reader.Read(p[:min(int64(len(p)), u.left)])
	// Withhold the final chunk until EOF. Otherwise the core could publish
	// a valid prefix of a file that grew since preview.
	if int64(n) == u.left && err == nil {
		var extra [1]byte
		if _, err = io.ReadFull(u.reader, extra[:]); err == nil {
			return 0, errors.New("image upload exceeds declared size")
		}
	}
	if err != nil && err != io.EOF {
		return 0, err
	}
	u.left -= int64(n)
	return n, err
}
