package daemon

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/imageartifact"
	"github.com/alekzonder/tariboy/internal/core/imageprovenance"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/image"
	"github.com/alekzonder/tariboy/internal/imagefile"
	"github.com/alekzonder/tariboy/internal/imageportable"
	"github.com/alekzonder/tariboy/internal/paths"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/internal/testutil/moduleapitest"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// This starts Run, which changes the process PATH.
func TestPrivateAPIImageTransferMount(t *testing.T) {
	var private string
	d := startTasksAtReady(t, newModuleBase(t), t.TempDir(), Options{
		Modules: "off", runtimeDir: testutil.ShortDir(t),
		onPrivateAPI: func(p *privateAPI) { private = p.listener.Addr().String() },
	})
	defer d.stop()
	for _, op := range []string{"export", "validate", "apply"} {
		path := modproto.APIPrefix + "images/" + op
		if code, body := unixCall(t, private, "POST", path, ""); code != http.StatusUnauthorized {
			t.Errorf("unauthenticated private %s = %d %s", path, code, body)
		}
		if code, body := unixCall(t, d.p.Socket(), "POST", path, ""); code != http.StatusNotFound {
			t.Errorf("operator %s = %d %s", path, code, body)
		}
	}
}

func moduleImageTransfer(t *testing.T) (*image.Store, *managerParts, imageportable.Service) {
	t.Helper()
	images, mg, pl := moduleImageAPI(t)
	env, err := pl.host.AddEmbedded(modulehost.Manifest{
		Name: "stores", Version: "1", ProtocolVersion: modproto.ProtocolV2,
		Permissions: []string{modproto.PermImagesPortable},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pl.host.StopEmbedded(env.Name) })
	client := moduleapitest.Serve(t, pl.modules.api.PrivateHandler(), env.Token)
	return images, mg, imageportable.Service{StagingRoot: t.TempDir(), Artifacts: client}
}

func TestModuleAPIImageTransfer(t *testing.T) {
	t.Parallel()
	images, mg, service := moduleImageTransfer(t)
	ctx := t.Context()
	ref := image.Ref{Name: "source", Tag: "latest"}
	src := &imagefile.V2{SchemaVersion: 2, Dir: t.TempDir(), ImageVersion: "1.0.0"}
	manifest, raw, err := image.BuildV2Archive(src, imagefile.ResolveRoots{}, ref, images, time.Now, nil)
	if err != nil {
		t.Fatal(err)
	}
	var remote, local bytes.Buffer
	if err := service.Export(ctx, ref.String(), &remote); err != nil {
		t.Fatal(err)
	}
	direct := imageportable.Service{StagingRoot: t.TempDir(), Artifacts: imageartifact.Service{Images: images}}
	if err := direct.Export(ctx, ref.String(), &local); err != nil || !bytes.Equal(local.Bytes(), remote.Bytes()) {
		t.Fatalf("private and local exports differ: %v", err)
	}
	preview := func() string {
		t.Helper()
		p, err := service.Preview(ctx, bytes.NewReader(remote.Bytes()), int64(remote.Len()))
		if err != nil || p.Ref != ref.String() || p.Digest != manifest.Digest || p.ImportID == "" {
			t.Fatalf("preview = %+v, %v", p, err)
		}
		return p.ImportID
	}
	got, err := service.Apply(ctx, preview(), "")
	if err != nil || !got.Reused || got.Ref != ref.String() || got.Digest != manifest.Digest {
		t.Fatalf("reuse = %+v, %v", got, err)
	}

	dest := image.Ref{Name: "copy", Tag: "stable"}
	provenance := imageprovenance.Store{DB: mg.cctx.Store.DB}
	if err := provenance.Upsert(imageprovenance.Record{Ref: dest.String(), Digest: "stale", SourceCWD: "/gone", BuiltAt: time.Now().UTC().Format(time.RFC3339Nano)}); err != nil {
		t.Fatal(err)
	}
	id := preview()
	staged := filepath.Join(service.StagingRoot, id, "image.tar.gz")
	raw[0] ^= 1
	if err := os.WriteFile(staged, raw, 0600); err != nil {
		t.Fatal(err)
	}
	_, err = service.Apply(ctx, id, dest.String())
	checkImageTransferError(t, err, 409, "image_import_failed", "sha256 mismatch")
	if images.Exists(dest) {
		t.Fatal("published changed staging file")
	}
	raw[0] ^= 1
	if err := os.WriteFile(staged, raw, 0600); err != nil {
		t.Fatal(err)
	}
	got, err = service.Apply(ctx, id, dest.String())
	if err != nil || got.Reused || got.Ref != dest.String() || got.Digest == manifest.Digest {
		t.Fatalf("rename = %+v, %v", got, err)
	}
	if installed, err := images.Inspect(dest); err != nil || installed.Name != dest.Name || installed.Digest != got.Digest {
		t.Fatalf("installed = %+v, %v", installed, err)
	}
	if _, ok, err := provenance.Get(dest.String()); err != nil || ok {
		t.Fatalf("stale provenance after rename: ok=%v, err=%v", ok, err)
	}

	conflict := image.Ref{Name: "taken", Tag: "stable"}
	if err := os.WriteFile(filepath.Join(src.Dir, "prompt.md"), []byte("different"), 0600); err != nil {
		t.Fatal(err)
	}
	src.Prompts = []imagefile.PromptEntry{{File: "./prompt.md"}}
	existing, err := image.BuildV2(src, imagefile.ResolveRoots{}, conflict, images, time.Now, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = service.Apply(ctx, preview(), conflict.String())
	checkImageTransferError(t, err, 409, "image_import_failed", existing.Digest)
	if digest, err := images.Resolve(conflict); err != nil || digest != existing.Digest {
		t.Fatalf("failed install changed tag to %q, err=%v", digest, err)
	}
}

func checkImageTransferError(t *testing.T, err error, status int, code, detail string) {
	t.Helper()
	var se *modproto.ServiceError
	if !errors.As(err, &se) || se.Status != status || se.Code != code || !strings.Contains(se.Msg, detail) {
		t.Fatalf("got %v, want %d %s with %q", err, status, code, detail)
	}
}

func installImageModule(t *testing.T, dir, name string) {
	t.Helper()
	root := filepath.Join(dir, name, "1")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name, "active-version"), []byte("1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	manifest := fmt.Sprintf(`{"name":%q,"version":"1","protocol_version":2,"exec":"run.sh"}`, name)
	if err := os.WriteFile(filepath.Join(root, "module.json"), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestModuleAPIImageTransferModuleRemoval(t *testing.T) {
	t.Parallel()
	images, mg, service := moduleImageTransfer(t)
	ctx := t.Context()
	dir := paths.New(mg.cctx.BaseDir).ModulesDir()
	installImageModule(t, dir, "widget")
	ref := image.Ref{Name: "widget-image", Tag: "latest"}
	src := &imagefile.V2{SchemaVersion: 2, Dir: t.TempDir(), Capabilities: []imagefile.V2Capability{{Name: "widget"}}}
	if _, err := image.BuildV2(src, imagefile.ResolveRoots{}, ref, images, time.Now, modulehost.ResolveInstalled(dir)); err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	if err := service.Export(ctx, ref.String(), &archive); err != nil {
		t.Fatal(err)
	}
	preview := func() (imageportable.Preview, error) {
		return service.Preview(ctx, bytes.NewReader(archive.Bytes()), int64(archive.Len()))
	}
	p, err := preview()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(dir, "widget")); err != nil {
		t.Fatal(err)
	}
	dest := image.Ref{Name: "widget-copy", Tag: "stable"}
	_, err = service.Apply(ctx, p.ImportID, dest.String())
	checkImageTransferError(t, err, 409, "image_import_failed", "widget")
	if images.Exists(dest) {
		t.Fatal("published image with missing module")
	}
	_, err = preview()
	checkImageTransferError(t, err, 400, "bad_archive", "widget")
}

func TestModuleAPIImageTransferAlternatingTag(t *testing.T) {
	t.Parallel()
	images, mg, service := moduleImageTransfer(t)
	dir := paths.New(mg.cctx.BaseDir).ModulesDir()
	installImageModule(t, dir, "widget")
	installImageModule(t, dir, "gadget")
	ref := image.Ref{Name: "moving", Tag: "latest"}
	type generation struct {
		digest       string
		archive      []byte
		capabilities []string
	}
	build := func(names ...string) generation {
		t.Helper()
		src := &imagefile.V2{SchemaVersion: 2, Dir: t.TempDir()}
		for _, name := range names {
			src.Capabilities = append(src.Capabilities, imagefile.V2Capability{Name: name})
		}
		m, archive, err := image.BuildV2Archive(src, imagefile.ResolveRoots{}, ref, images, time.Now, modulehost.ResolveInstalled(dir))
		if err != nil {
			t.Fatal(err)
		}
		return generation{m.Digest, archive, names}
	}
	first := build("widget", "gadget")
	second := build("gadget", "widget")
	current, next := second, first
	for range 4 {
		header, body, err := service.Artifacts.OpenImageArtifact(t.Context(), ref.String())
		if err != nil {
			t.Fatal(err)
		}
		unlock := image.LockRef(ref.Name)
		err = images.SetTag(ref, next.digest)
		unlock()
		if err != nil {
			body.Close()
			t.Fatal(err)
		}
		raw, err := io.ReadAll(body)
		closeErr := body.Close()
		if err != nil || closeErr != nil || !bytes.Equal(raw, current.archive) || header.Ref != ref.String() ||
			header.Digest != current.digest || !slices.Equal(header.Capabilities, current.capabilities) ||
			header.SHA256 != fmt.Sprintf("%x", sha256.Sum256(raw)) || header.Size != int64(len(raw)) {
			t.Fatalf("mixed export: header=%+v want digest=%s, read=%v close=%v", header, current.digest, err, closeErr)
		}
		current, next = next, current
	}
}
