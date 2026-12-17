package daemon

import (
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/image"
	"github.com/alekzonder/tariboy/internal/imagefile"
	"github.com/alekzonder/tariboy/internal/testutil"
	"github.com/alekzonder/tariboy/internal/testutil/moduleapitest"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func moduleImageAPI(t *testing.T) (*image.Store, *managerParts, *moduleHostParts) {
	t.Helper()
	o := phaseOptions(t)
	o.Modules, o.runtimeDir = "off", testutil.ShortDir(t)
	proc, c, _ := phaseCore(t, o)
	tk, err := buildTasks(proc, c)
	if err != nil {
		t.Fatal(err)
	}
	px, err := buildProxy(t.Context(), o, proc, c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(px.limitEvents.Close)
	pl := buildModuleHost(proc, c)
	t.Cleanup(pl.host.StopAll)
	mg := buildManager(t.Context(), o, proc, c, tk, px, pl)
	t.Cleanup(mg.cctx.Operations.Shutdown)
	t.Cleanup(pl.modules.api.StopOperations)
	return tk.images, mg, pl
}

func TestModuleAPIReadsLatestImageFromDaemon(t *testing.T) {
	t.Parallel()
	images, _, pl := moduleImageAPI(t)
	env, err := pl.host.AddEmbedded(modulehost.Manifest{
		Name: "reader", Version: "1", ProtocolVersion: modproto.ProtocolV2,
		Permissions: []string{modproto.PermImagesLatest},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { pl.host.StopEmbedded(env.Name) })
	client := moduleapitest.Serve(t, pl.modules.api, env.Token)

	src := &imagefile.V2{SchemaVersion: 2, Dir: t.TempDir(), ImageVersion: "1.2.3"}
	ref := image.Ref{Name: "published", Tag: "latest"}
	if _, err := image.BuildV2(src, imagefile.ResolveRoots{}, ref, images, time.Now, nil); err != nil {
		t.Fatal(err)
	}
	got, err := client.LatestImages(t.Context(), modproto.LatestImagesRequest{Names: []string{ref.Name}})
	want := modproto.LatestImage{Name: ref.Name, Status: "built", Version: src.ImageVersion}
	if err != nil || len(got.Rows) != 1 || got.Rows[0] != want {
		t.Fatalf("LatestImages = %+v, %v, want %+v", got, err, want)
	}
}
