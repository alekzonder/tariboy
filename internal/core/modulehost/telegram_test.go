package modulehost

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/alekzonder/tariboy/internal/bundled"
	"github.com/alekzonder/tariboy/internal/core/mail"
	"github.com/alekzonder/tariboy/internal/testutil"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

func TestManifestDeclaresTelegramOperatorAndMailSurfaces(t *testing.T) {
	t.Parallel()
	manifest := TelegramManifest("1.2.3")
	if err := manifest.Validate(); err != nil {
		t.Fatal(err)
	}
	if !manifest.IsModule() || manifest.Version != "1.2.3" || len(manifest.API.Commands) != 0 ||
		manifest.Name != "telegram" || manifest.Exec != "tariboy-module-telegram" || len(manifest.OperatorCommands) != 3 {
		t.Fatalf("manifest = %+v", manifest)
	}
	if manifest.OperatorCommands[0].Path != "configure" || manifest.OperatorCommands[1].Path != "chat.setup" || manifest.OperatorCommands[2].Path != "status" {
		t.Fatalf("commands = %+v", manifest.OperatorCommands)
	}
	if !manifest.Mail.Send || !manifest.Mail.Receive || !manifest.HasType("mail-source") || !manifest.HasType("mail-sink") {
		t.Fatalf("mail = %+v types = %v", manifest.Mail, manifest.Types)
	}
	if manifest.Settings == nil || len(manifest.Settings.Sections) != 2 {
		t.Fatalf("settings = %+v", manifest.Settings)
	}
}

func TestTelegramPermissions(t *testing.T) {
	t.Parallel()
	m := TelegramManifest("1.0.0")
	if !slices.Equal(m.Permissions, []string{modproto.PermMailSend, modproto.PermTelegramCallbacks}) {
		t.Fatalf("permissions = %v", m.Permissions)
	}
	if CheckPermissions(m, false) == nil || CheckPermissions(m, true) == nil {
		t.Fatal("ordinary installation accepted telegram.callbacks")
	}
	m.Name = "compose"
	if checkPermissions(m, true, true) == nil {
		t.Fatal("another trusted provider accepted telegram.callbacks")
	}
}

func TestPrepareTelegram(t *testing.T) {
	t.Parallel()
	m := TelegramManifest("1.0.0")
	dir := t.TempDir()
	core := filepath.Join(dir, "private.sock")
	src := BundledModule{Manifest: m, Executable: filepath.Join(dir, m.Exec)}
	h := moduleHost(t, nil)
	wrong := src
	wrong.Manifest.Exec = "tariboy-module-other"
	if _, err := h.prepareProvider(t.Context(), wrong, core, bundled.Telegram(m.Version)); err == nil {
		t.Fatal("accepted Telegram declaration with a different executable")
	}
	if _, err := h.prepareProvider(t.Context(), src, core, bundled.Telegram(m.Version)); err != nil {
		t.Fatal(err)
	}
	if h.serving[m.Name] != nil || h.Restart(m.Name) != ErrNotFound {
		t.Fatal("announced missing Telegram sibling")
	}
}

func TestTelegramSiblingManifest(t *testing.T) {
	t.Parallel()
	m := TelegramManifest("1.0.0")
	core := filepath.Join(testutil.ShortDir(t), "private.sock")
	src := supervisedFixture(t, core, m, "true")
	if _, err := readBundledManifest(t.Context(), src.Executable, false); err == nil {
		t.Fatal("ordinary discovery accepted telegram.callbacks")
	}
	src.Manifest.Version = "2.0.0"
	h := moduleHost(t, nil)
	if _, err := h.prepareProvider(t.Context(), src, core, bundled.Telegram(m.Version)); err != nil {
		t.Fatal(err)
	}
	if _, found, err := h.cfg.Store.Get(m.Name); err != nil || found {
		t.Fatalf("installed a different Telegram version: %v, %v", found, err)
	}
}

func TestSupervisedTelegram(t *testing.T) {
	t.Parallel()
	m := TelegramManifest("1.0.0")
	core := filepath.Join(testutil.ShortDir(t), "private.sock")
	src := supervisedFixture(t, core, m, `[ -n "$TARIBOY_MODULE_TOKEN" ]`)
	off := moduleHost(t, func(cfg *HostConfig) { cfg.ModulesOff = true })
	if _, err := off.prepareProvider(t.Context(), src, core, bundled.Telegram(m.Version)); err != nil {
		t.Fatal(err)
	}
	if _, found, err := off.cfg.Store.Get(m.Name); err != nil || found {
		t.Fatalf("modules off installed Telegram: %v, %v", found, err)
	}

	h := moduleHost(t, nil)
	box := h.cfg.Mail.(*mail.Mail)
	box.SetModuleWakeHook(h.WakeModules)
	if _, err := h.prepareProvider(t.Context(), src, core, bundled.Telegram(m.Version)); err != nil {
		t.Fatal(err)
	}
	if err := h.StartAll(t.Context()); err != nil {
		t.Fatal(err)
	}
	id := waitSupervised(t, h, m.Name)
	if !slices.Equal(id.Permissions, m.Permissions) || !id.Send {
		t.Fatalf("grants = %v", id.Permissions)
	}
	sent := sendToModule(t, box, m.Name, "hello")
	if !testutil.WaitFor(2*time.Second, func() bool {
		got, _, err := box.Show("module:telegram", sent.ID)
		return err == nil && got.CloseNote == mail.CloseNoteDelivered
	}) {
		t.Fatal("Telegram did not receive and acknowledge the letter")
	}
	if err := h.Restart(m.Name); err != nil {
		t.Fatal(err)
	}
	next := waitSupervised(t, h, m.Name)
	select {
	case <-id.Lifetime():
	default:
		t.Fatal("prior Telegram token still live")
	}
	if next.Lifetime() == id.Lifetime() {
		t.Fatal("reused Telegram lifetime")
	}
}
