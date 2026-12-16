package protocol

import (
	"encoding/json"
	"testing"
)

func TestImageArtifactJSON(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		value any
		want  string
	}{
		{ImageArtifact{Ref: "demo:latest", Digest: "id", SHA256: "hash", Size: 12, Capabilities: []string{}}, `{"ref":"demo:latest","digest":"id","sha256":"hash","size":12,"capabilities":[]}`},
		{ImageInstallResult{Ref: "demo:latest", Digest: "id"}, `{"ref":"demo:latest","digest":"id","reused":false}`},
	} {
		got, err := json.Marshal(tt.value)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != tt.want {
			t.Errorf("%T JSON = %s, want %s", tt.value, got, tt.want)
		}
	}
}
