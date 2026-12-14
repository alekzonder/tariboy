package plugins

import "github.com/alekzonder/tariboy/internal/telegramproto"

// TelegramManifest is the pinned declaration of the bundled Telegram module.
func TelegramManifest(version string) Manifest {
	m, err := ParseManifest(telegramproto.ManifestJSON(version))
	if err != nil {
		panic(err) // The declaration is compiled into both binaries.
	}
	return m
}
