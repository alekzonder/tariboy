package clientgen

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/alekzonder/tariboy/next/internal/contract"
	"github.com/alekzonder/tariboy/next/libs/rpckit"
)

const sample = `{"openrpc":"1.4.0","x-tariboy-apis":{"sample":"1.0.0"},"methods":[{"name":"sample.messages.get","paramStructure":"by-name","params":[{"name":"id","schema":{"type":"integer","format":"uint64"}}],"result":{"schema":{"$ref":"#/components/schemas/Node"}},"x-tariboy-transports":["http","ws"]}],"components":{"schemas":{"Node":{"type":"object","properties":{"next":{"$ref":"#/components/schemas/Node"}}}}}}`

func TestGenerate(t *testing.T) {
	for _, lang := range []string{"go", "ts"} {
		out, err := Generate([]byte(sample), lang)
		if err != nil {
			t.Fatal(err)
		}
		expected := "*uint64"
		if lang == "ts" {
			expected = "bigint"
		}
		if !bytes.Contains(out["sample"], []byte(expected)) {
			t.Fatal(string(out["sample"]))
		}
		for _, bad := range []string{strings.Replace(sample, "#/components/schemas/Node", "https://bad", 1), strings.Replace(sample, "Node", "Missing", 1), strings.ReplaceAll(sample, "sample", "../foo"), strings.Replace(sample, "messages", "\n", 1), strings.Replace(sample, "integer", "nonsense", 1), strings.Replace(sample, "next\":", "a_b\":{},\"a-b\":", 1)} {
			if _, err := Generate([]byte(bad), lang); err == nil {
				t.Fatalf("accepted %s", bad)
			}
		}
	}
}

func TestUnsupportedContracts(t *testing.T) {
	for _, raw := range []string{
		`{"openapi":"3.1.1","info":{"version":"1.0.0"}}`,
		strings.Replace(sample, `"http","ws"`, `"unknown"`, 1),
		strings.Replace(sample, `"type":"object","properties":{"next":{"$ref":"#/components/schemas/Node"}}`, `"$ref":"#/components/schemas/Node"`, 1),
		strings.Replace(sample, `"type":"integer"`, `"oneOf":[],"type":"integer"`, 1),
	} {
		if _, err := Generate([]byte(raw), "ts"); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}

func TestLocalDiscoveryClient(t *testing.T) {
	raw := []byte(`{"openapi":"3.1.1","info":{"version":"1.0.0"},"paths":{"/openrpc.json":{"get":{"operationId":"openRpc","responses":{"200":{"content":{"application/json":{"schema":{"type":"object"}}}}}}}}}`)
	for _, lang := range []string{"go", "ts"} {
		files, err := Generate(raw, lang)
		if err != nil || !bytes.Contains(files["http"], []byte("/openrpc.json")) {
			t.Fatal(lang, err)
		}
	}
}

func TestProfileLimitsAndNullableOutput(t *testing.T) {
	for _, bad := range []string{
		strings.Replace(sample, `"properties":`, `"required":["bad"],"properties":`, 1),
		strings.Replace(sample, `"properties":`, `"properties":false,"other":`, 1),
		strings.Replace(sample, `"methods":`, `"methods":[], "methods":`, 1),
		strings.Replace(sample, `"openrpc":`, `"extra":`+strings.Repeat("[", 130)+strings.Repeat("]", 130)+`,"openrpc":`, 1),
	} {
		if _, err := Generate([]byte(bad), "go"); err == nil {
			t.Error("accepted invalid profile")
		}
	}
	out, err := Generate([]byte(strings.Replace(sample, `"type":"integer"`, `"type":["integer","null"]`, 1)), "ts")
	if err != nil || !bytes.Contains(out["sample"], []byte("bigint | null")) {
		t.Fatal(err)
	}
}

func TestWatchConflict(t *testing.T) {
	raw := `{"openrpc":"1.4.0","x-tariboy-apis":{"core":"1.0.0"},"methods":[{"name":"core.agent.list","paramStructure":"by-name","params":[],"result":{"schema":true},"x-tariboy-transports":["http","ws"],"x-tariboy-watch":{"subscribe":"daemon.watch","notify":"daemon.changed","cancel":"daemon.unwatch"}},{"name":"core.agent.watch-list","paramStructure":"by-name","params":[],"result":{"schema":true},"x-tariboy-transports":["ws"]}]}`
	if _, err := Generate([]byte(raw), "go"); err == nil {
		t.Fatal("generated duplicate watch method")
	}
}

func TestProviderWatchGeneration(t *testing.T) {
	raw := strings.Replace(sample, `"x-tariboy-transports"`, `"x-tariboy-watch":{"events":["sample.updated"],"subscribe":"daemon.watch","notify":"daemon.changed","cancel":"daemon.unwatch"},"x-tariboy-transports"`, 1)
	for lang, helper := range map[string]string{"go": "WatchGet", "ts": "watch: async"} {
		files, err := Generate([]byte(raw), lang)
		if err != nil || !bytes.Contains(files["sample"], []byte(helper)) {
			t.Fatal(lang, err)
		}
		for _, bad := range []string{strings.Replace(raw, "sample.updated", "other.updated", 1), strings.Replace(raw, "daemon.changed", "sample.changed", 1), strings.Replace(raw, `"sample.updated"`, "", 1), strings.Replace(raw, `,"ws"`, "", 1)} {
			if _, err := Generate([]byte(bad), lang); err == nil {
				t.Fatal("accepted invalid watch", bad)
			}
		}
	}
}

func TestProviderStream(t *testing.T) {
	raw := strings.Replace(sample, `"x-tariboy-transports"`, `"x-tariboy-stream":{"mode":"persistent","eventSchema":{"$ref":"#/components/schemas/Node"}},"x-tariboy-transports"`, 1)
	for lang, want := range map[string]string{"ts": "c.stream<MessagesGetEvent>", "go": "StreamGet("} {
		files, err := Generate([]byte(raw), lang)
		if err != nil || !strings.Contains(string(files["sample"]), want) {
			t.Fatalf("%s: %v %s", lang, err, files["sample"])
		}
		for _, bad := range []string{strings.Replace(raw, "persistent", "unknown", 1), strings.Replace(raw, "schemas/Node", "schemas/Oops", 2), strings.Replace(raw, `"http","ws"`, `"http"`, 1)} {
			if _, err := Generate([]byte(bad), lang); err == nil {
				t.Fatalf("accepted %s", bad)
			}
		}
	}
}

func TestStreamNilCollection(t *testing.T) {
	m := rpckit.Method{Name: "sample.log.read", Params: json.RawMessage(`{"type":"object"}`), Result: json.RawMessage(`{"type":"boolean"}`), Stream: &rpckit.Stream{Mode: "buffered", EventSchema: json.RawMessage(`{"type":"array","items":{"type":"string"}}`)}}
	doc, err := contract.Build("sample", map[string]contract.Source{"sample": {Version: "1.0.0", Methods: []rpckit.Method{m}}})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	files, err := Generate(raw, "ts")
	if err != nil || !strings.Contains(string(files["sample"]), "export type LogReadEvent = Array<string> | null") {
		t.Fatal(string(files["sample"]), err)
	}
}

func TestOptionalUsageFieldsKeepClientMinimums(t *testing.T) {
	doc := contract.Document{APIs: map[string]string{"core": "1.11.0"}, Methods: []contract.Method{{
		Name: "core.thread.send", ParamStructure: "by-name", Transports: []string{"ws"},
		Params: []contract.Descriptor{{Name: "attachment_batch_id", Schema: map[string]any{"type": "string"}}},
		Result: &contract.Descriptor{Schema: map[string]any{"type": "object"}},
	}}}
	c, err := rpcClient(doc, "core")
	if err != nil || c.version != "1.8.0" || len(c.ops[0].fieldVersions) != 1 || c.ops[0].fieldVersions[0].since != "1.9.0" {
		t.Fatalf("client minimum %q: %v", c.version, err)
	}
}

func TestAgentAttachmentClientMinimum(t *testing.T) {
	for _, name := range []string{"core.iteration.start", "core.thread.fork"} {
		c := client{owner: "core"}
		op := operation{name: name}
		c.minimumVersion(&op, object{"attachment_batch_id": "string"}, "1.17.0")
		if c.version != "1.8.0" || len(op.fieldVersions) != 1 || op.fieldVersions[0].since != "1.17.0" {
			t.Errorf("%s: %+v", name, op)
		}
	}
}
