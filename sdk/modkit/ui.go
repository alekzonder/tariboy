package modkit

import (
	"encoding/json"

	"github.com/alekzonder/tariboy/sdk/protocol"
)

// NewUI encodes screens for Manifest.UI. Request protocol.PermUIDisplay separately.
func NewUI(screens ...protocol.UIScreen) json.RawMessage {
	raw, err := json.Marshal(protocol.UI{Version: protocol.UIVersion, Screens: screens})
	if err != nil {
		panic(err)
	}
	return raw
}
