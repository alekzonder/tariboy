package protocol

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

const transferSHA = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
const transferArtifactJSON = `{"ref":"demo:latest","digest":"id","sha256":"` + transferSHA + `","size":3,"capabilities":[]}`

func transferArtifact() ImageArtifact {
	return ImageArtifact{Ref: "demo:latest", Digest: "id", SHA256: transferSHA, Size: 3, Capabilities: []string{}}
}

func framedMetadata(metadata string) []byte {
	return append(binary.BigEndian.AppendUint32(nil, uint32(len(metadata))), metadata...)
}

func TestImageTransferHeader(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		target *string
		want   string
	}{
		{nil, `{"artifact":` + transferArtifactJSON + `}`},
		{new(""), `{"artifact":` + transferArtifactJSON + `,"target":""}`},
		{new("new:tag"), `{"artifact":` + transferArtifactJSON + `,"target":"new:tag"}`},
	} {
		artifact := transferArtifact()
		header, err := ImageTransferHeader(artifact, tc.target)
		if err != nil || !bytes.Equal(header, framedMetadata(tc.want)) {
			t.Fatalf("header = %q, %v, want framed %s", header, err, tc.want)
		}
		r := bytes.NewBuffer(append(header, "abc"...))
		got, target, err := ReadImageTransferHeader(r, int64(r.Len()), tc.target != nil)
		if err != nil || !reflect.DeepEqual(got, artifact) || (tc.target != nil && target != *tc.target) || r.String() != "abc" {
			t.Errorf("decoded = %+v, %q, %v, remaining = %q", got, target, err, r)
		}
	}
}

func TestImageTransferLengths(t *testing.T) {
	t.Parallel()
	header := framedMetadata(`{"artifact":` + transferArtifactJSON + `}`)
	length := int64(len(header)) + 3
	for _, n := range []int64{-1, 0, 3, length - 1, length + 1, 1<<63 - 1} {
		if _, _, err := ReadImageTransferHeader(bytes.NewReader(header), n, false); err == nil {
			t.Errorf("accepted Content-Length %d", n)
		}
	}
	for _, raw := range [][]byte{header[:3], header[:len(header)-1], make([]byte, 4), {255, 255, 255, 255}} {
		if _, _, err := ReadImageTransferHeader(bytes.NewReader(raw), length, false); err == nil {
			t.Errorf("accepted invalid header %q", raw)
		}
	}
}

func TestImageTransferLimits(t *testing.T) {
	t.Parallel()
	if MaxImageArtifactBytes != 64<<20 || MaxServiceRequestBody != 16<<20 {
		t.Fatal("image transfer limits changed")
	}
	a := transferArtifact()
	a.Size = MaxImageArtifactBytes
	a.Capabilities = []string{"workdir", "context"}
	header, err := ImageTransferHeader(a, new(""))
	if err != nil {
		t.Fatal(err)
	}
	target := strings.Repeat("a", MaxServiceRequestBody+4-len(header))
	header, err = ImageTransferHeader(a, &target)
	if err != nil || len(header) != MaxServiceRequestBody+4 {
		t.Fatalf("at limit: header length %d, %v", len(header), err)
	}
	got, to, err := ReadImageTransferHeader(bytes.NewReader(header), int64(len(header))+a.Size, true)
	if err != nil || !reflect.DeepEqual(got, a) || to != target {
		t.Fatalf("at limit: got %+v, target length %d, %v", got, len(to), err)
	}
	target += "a"
	if _, err := ImageTransferHeader(a, &target); err == nil {
		t.Error("encoded oversized metadata")
	}
	// Keep the frame within the total limit, exceeding only the metadata limit.
	header = append(header, ' ')
	binary.BigEndian.PutUint32(header, MaxServiceRequestBody+1)
	r := bytes.NewReader(header)
	if _, _, err := ReadImageTransferHeader(r, int64(len(header))+1, true); err == nil || r.Len() != len(header)-4 {
		t.Error("did not reject oversized metadata at prefix")
	}
}

func TestImageTransferRejectsInvalidMetadata(t *testing.T) {
	t.Parallel()
	metadata := `{"artifact":` + transferArtifactJSON + `,"target":""}`
	for _, tc := range []struct {
		old, replacement string
	}{
		{metadata, `{}`},
		{metadata, `{"target":""}`},
		{metadata, metadata + `{}`},
		{transferArtifactJSON, `null`},
		{transferArtifactJSON, `[]`},
		{`"artifact":`, `"artifact":{},"artifact":`},
		{`"target":""`, `"target":null`},
		{`"target":""`, `"target":false`},
		{`"target":""`, `"target":"","target":""`},
		{`"target":""`, `"target":"","path":"/tmp"`},
		{`"ref":`, `"Ref":`},
		{`"ref":`, `"ref":"x","ref":`},
		{`"ref":`, `"import_id":"id","ref":`},
		{`"id"`, `null`},
		{`"id"`, `""`},
		{`"id"`, `"\udc00"`},
		{`"id"`, "\"\xff\""},
		{`"size":3`, `"size":"3"`},
		{transferSHA, `bad`},
		{`,"capabilities":[]`, ``},
		{`[]`, `null`},
		{`[]`, `[null]`},
		{`[]`, `[1]`},
	} {
		raw := framedMetadata(strings.Replace(metadata, tc.old, tc.replacement, 1))
		if _, _, err := ReadImageTransferHeader(bytes.NewReader(raw), int64(len(raw))+3, true); err == nil {
			t.Errorf("accepted %s", raw[4:])
		}
	}
	for _, apply := range []bool{false, true} {
		raw := framedMetadata(metadata)
		if apply {
			raw = framedMetadata(`{"artifact":` + transferArtifactJSON + `}`)
		}
		if _, _, err := ReadImageTransferHeader(bytes.NewReader(raw), int64(len(raw))+3, apply); err == nil {
			t.Errorf("accepted wrong target presence for apply=%t", apply)
		}
	}
}

func TestImageTransferRejectsInvalidArtifact(t *testing.T) {
	t.Parallel()
	for _, modify := range []func(*ImageArtifact){
		func(a *ImageArtifact) { a.Size = 0 },
		func(a *ImageArtifact) { a.Size = -1 },
		func(a *ImageArtifact) { a.Size = MaxImageArtifactBytes + 1 },
		func(a *ImageArtifact) { a.Ref = "" },
		func(a *ImageArtifact) { a.Digest = "" },
		func(a *ImageArtifact) { a.SHA256 = strings.Repeat("g", 64) },
		func(a *ImageArtifact) { a.Capabilities = nil },
	} {
		a := transferArtifact()
		modify(&a)
		if _, err := ImageTransferHeader(a, nil); err == nil {
			t.Errorf("encoded invalid artifact %+v", a)
		}
		raw, err := json.Marshal(a)
		if err != nil {
			t.Fatal(err)
		}
		frame := framedMetadata(`{"artifact":` + string(raw) + `}`)
		if _, _, err := ReadImageTransferHeader(bytes.NewReader(frame), int64(len(frame))+a.Size, false); err == nil {
			t.Errorf("decoded invalid artifact %+v", a)
		}
	}
	if _, err := ImageTransferHeader(transferArtifact(), new("\xff")); err == nil {
		t.Error("encoded invalid UTF-8 target")
	}
}

func TestImageTransferJSON(t *testing.T) {
	t.Parallel()
	if PermImagesPortable != "images.portable" {
		t.Fatal(PermImagesPortable)
	}
	for _, tc := range []struct {
		out     any
		valid   string
		invalid []string
	}{
		{&ImageExportRequest{}, `{"ref":"demo"}`, []string{`{"ref":""}`, `{"ref":"\ud800"}`, `{"ref":"demo","path":"x"}`, `{"ref":"demo","ref":"other"}`}},
		{&ImageValidationResult{}, `{"valid":true}`, []string{`{"valid":null}`, `{"valid":false}`, `{"valid":true,"valid":true}`}},
		{&ImageInstallResult{}, `{"ref":"demo","digest":"id","reused":false}`, []string{
			`{"ref":"demo","digest":"id"}`,
			`{"ref":"demo","digest":"id","reused":null}`,
			`{"ref":"demo","digest":"id","reused":false,"reused":true}`,
			`{"digest":"id","reused":false}`,
			`{"ref":"demo","reused":false}`,
			`{"ref":"demo","digest":"","reused":false}`,
			`{"ref":"demo","digest":"\ud800","reused":false}`,
		}},
	} {
		if err := json.Unmarshal([]byte(tc.valid), tc.out); err != nil {
			t.Fatal(err)
		}
		if got, err := json.Marshal(tc.out); err != nil || string(got) != tc.valid {
			t.Fatalf("round trip = %s, %v", got, err)
		}
		for _, raw := range append(tc.invalid, `{}`, `null`) {
			if err := json.Unmarshal([]byte(raw), tc.out); err == nil {
				t.Errorf("%T accepted %s", tc.out, raw)
			}
		}
	}
}

func TestImageTransferUnicodeEscapes(t *testing.T) {
	t.Parallel()
	raw := framedMetadata(`{"artifact":` + transferArtifactJSON + `,"target":"\ud83c\udf31\\ud800�"}`)
	_, target, err := ReadImageTransferHeader(bytes.NewReader(raw), int64(len(raw))+3, true)
	if err != nil || target != `🌱\ud800�` {
		t.Fatalf("target = %q, %v", target, err)
	}
}
