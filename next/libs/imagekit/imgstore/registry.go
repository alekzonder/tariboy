package imgstore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	dk "github.com/alekzonder/tariboy/next/libs/diagnostickit"
	"github.com/alekzonder/tariboy/next/libs/imagekit/archive"
	"github.com/alekzonder/tariboy/next/libs/imagekit/paths"
	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/partial"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
)

type registryTransport struct {
	http.RoundTripper
	local string
}

func (t registryTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Scheme != "https" && !(t.local != "" && req.URL.Scheme == "http" && req.URL.Host == t.local) {
		return nil, errors.New("insecure registry transport")
	}
	if req.Response != nil && req.Response.Request.URL.Host != req.URL.Host {
		if req.Method != http.MethodGet && req.Method != http.MethodHead {
			return nil, errors.New("cross-host registry upload redirect")
		}
		req = req.Clone(req.Context())
		req.Header.Del("Authorization")
	}
	return t.RoundTripper.RoundTrip(req)
}

// RegistryHost canonicalizes an explicit HTTPS registry authority.
func RegistryHost(input string) (string, error) {
	host := strings.ToLower(input)
	if !strings.Contains(host, "/") {
		ref, err := remoteRef(host + "/check/image")
		if err == nil && ref.Context().Registry.Scheme() == "https" {
			return ref.Context().Registry.Name(), nil
		}
	}
	return "", dk.New("image.registry_invalid", "Use an HTTPS registry hostname with an optional port")
}

// VerifyRegistry checks the registry handshake without requesting repository permissions.
func VerifyRegistry(ctx context.Context, host string, auth authn.Authenticator) error {
	reg, err := name.NewRegistry(host, name.StrictValidation)
	if err != nil || reg.Scheme() != "https" {
		return dk.New("image.registry_invalid", "Invalid HTTPS registry")
	}
	tr, err := transport.NewWithContext(ctx, reg, auth, registryTransport{RoundTripper: remote.DefaultTransport}, nil)
	if err != nil {
		return registryError(ctx, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+reg.Name()+"/v2/", nil)
	if err != nil {
		return registryError(ctx, err)
	}
	res, err := tr.RoundTrip(req)
	if err != nil {
		return registryError(ctx, err)
	}
	defer res.Body.Close()
	if err = transport.CheckError(res, http.StatusOK); err != nil {
		return registryError(ctx, err)
	}
	return nil
}

func (s Store) registryOptions(ctx context.Context, ref name.Reference) ([]remote.Option, error) {
	tr := registryTransport{RoundTripper: remote.DefaultTransport}
	auth := remote.WithAuth(authn.Anonymous)
	if ref.Context().Registry.Scheme() == "http" {
		tr.local = ref.Context().Registry.Name()
	} else if s.RegistryAuth != nil {
		a, err := s.RegistryAuth(ref.Context().Registry.Name())
		if err != nil {
			return nil, err
		}
		auth = remote.WithAuth(a)
	}
	return []remote.Option{remote.WithContext(ctx), auth, remote.WithTransport(tr)}, nil
}

// ValidRegistryRef checks a remote image reference without contacting its registry.
func ValidRegistryRef(input string) bool { _, err := remoteRef(input); return err == nil }

func remoteRef(input string) (name.Reference, error) {
	if !RegistryRef(input) {
		return nil, errors.New("include registry hostname and repository")
	}
	repo, _, byDigest := strings.Cut(input, "@")
	r, err := ParseRef(repo)
	if err != nil {
		return nil, err
	}
	if byDigest && r.Name != repo {
		return nil, errors.New("use either a tag or digest")
	}
	ref, err := name.ParseReference(input)
	if err != nil {
		return nil, errors.New("invalid registry reference")
	}
	host := ref.Context().Registry
	if host.Scheme() != "https" && !strings.HasPrefix(host.Name(), "127.0.0.1:") {
		return nil, errors.New("registry requires HTTPS")
	}
	return ref, nil
}

// Remote errors can contain private URLs, headers or registry response bodies.
func registryError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var status *transport.Error
	if errors.As(err, &status) {
		switch status.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden:
			return dk.New("image.registry_denied", "registry access denied, check credentials on the daemon host")
		case http.StatusNotFound:
			return dk.New("image.registry_not_found", "registry image or blob not found")
		}
		return dk.New("image.registry_failed", fmt.Sprintf("registry request failed (HTTP %d)", status.StatusCode))
	}
	return dk.New("image.registry_failed", "registry transfer failed, check endpoint, TLS and credentials")
}

func (s Store) Push(ctx context.Context, source, target string) (archive.Image, error) {
	ref, err := remoteRef(target)
	if err != nil {
		return archive.Image{}, err
	}
	if _, ok := ref.(name.Tag); !ok || strings.LastIndex(target, ":") < strings.LastIndex(target, "/") {
		return archive.Image{}, errors.New("push requires a registry destination with tag")
	}
	img, err := s.OpenReferenceContext(ctx, source)
	if err != nil {
		return archive.Image{}, err
	}
	d := img.Manifest.Digest
	m, _, err := s.metadata(d)
	if err != nil {
		return archive.Image{}, err
	}
	obj, err := partial.CompressedToImage(localImage{s, d, m})
	if err != nil {
		return archive.Image{}, err
	}
	opts, err := s.registryOptions(ctx, ref)
	if err != nil {
		return archive.Image{}, err
	}
	if err = remote.Write(ref, obj, opts...); err != nil {
		return archive.Image{}, registryError(ctx, err)
	}
	return img, nil
}

func (s Store) Pull(ctx context.Context, input string) (archive.Image, error) {
	ref, err := remoteRef(input)
	if err != nil {
		return archive.Image{}, err
	}
	if err = paths.CheckImagesDir(s.Dir); err != nil {
		return archive.Image{}, err
	}
	opts, err := s.registryOptions(ctx, ref)
	if err != nil {
		return archive.Image{}, err
	}
	desc, err := remote.Get(ref, opts...)
	if err != nil {
		return archive.Image{}, registryError(ctx, err)
	}
	var m v1.Manifest
	if err = decodeManifest(desc.Manifest, &m); err != nil {
		return archive.Image{}, err
	}
	digest := hash(desc.Manifest)
	if digest != desc.Digest {
		return archive.Image{}, errors.New("registry manifest digest mismatch")
	}
	if dr, ok := ref.(name.Digest); ok && dr.DigestStr() != digest.String() {
		return archive.Image{}, errors.New("unexpected registry manifest")
	}
	for _, blob := range append([]v1.Descriptor{m.Config}, m.Layers...) {
		if err = s.fetch(ctx, ref, blob, opts); err != nil {
			return archive.Image{}, err
		}
	}
	if _, err = s.put(desc.Manifest, m.MediaType); err != nil {
		return archive.Image{}, err
	}
	repo, _, byDigest := strings.Cut(input, "@")
	var tags []string
	if !byDigest {
		r, _ := ParseRef(repo)
		repo = r.Name
		tags = []string{r.Tag}
	}
	return s.install(ctx, repo, digest.Hex, tags, true)
}

func (s Store) fetch(ctx context.Context, ref name.Reference, desc v1.Descriptor, opts []remote.Option) error {
	if cached, err := s.readBlob(desc.Digest.Hex, desc.Size); err == nil && int64(len(cached)) == desc.Size {
		return nil
	}
	layer, err := remote.Layer(ref.Context().Digest(desc.Digest.String()), opts...)
	if err != nil {
		return registryError(ctx, err)
	}
	r, err := layer.Compressed()
	if err != nil {
		return registryError(ctx, err)
	}
	defer r.Close()
	body, err := io.ReadAll(io.LimitReader(r, desc.Size+1))
	if err != nil {
		return registryError(ctx, err)
	}
	if int64(len(body)) != desc.Size || hash(body) != desc.Digest {
		return errors.New("registry blob digest mismatch")
	}
	return WriteFileAtomic(s.blob(desc.Digest.Hex), body)
}

func (s Store) install(ctx context.Context, repo, d string, tags []string, force bool) (archive.Image, error) {
	if err := s.materialize(ctx, d); err != nil {
		return archive.Image{}, err
	}
	if _, err := s.publish(ctx, repo, d, tags, force, nil); err != nil {
		return archive.Image{}, err
	}
	img, err := s.OpenDigest(repo, d)
	if len(tags) > 0 {
		img.Manifest.Tag = tags[0]
	}
	return img, err
}
