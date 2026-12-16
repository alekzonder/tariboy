package protocol

import (
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// MaxImageArtifactBytes bounds compressed runnable bytes independently of metadata.
const MaxImageArtifactBytes int64 = 64 << 20

type imageTransferMetadata struct {
	Artifact ImageArtifact `json:"artifact"`
	Target   *string       `json:"target,omitempty"`
}

func (a ImageArtifact) validTransfer() bool {
	if a.Size <= 0 || a.Size > MaxImageArtifactBytes || len(a.SHA256) != 64 || a.Capabilities == nil {
		return false
	}
	if _, err := hex.DecodeString(a.SHA256); err != nil || strings.ToLower(a.SHA256) != a.SHA256 {
		return false
	}
	if !utf8.ValidString(a.Ref) || !utf8.ValidString(a.Digest) || strings.TrimSpace(a.Ref) == "" || strings.TrimSpace(a.Digest) == "" {
		return false
	}
	for _, name := range a.Capabilities {
		// encoding/json decodes a null string element as the empty string.
		if name == "" || !utf8.ValidString(name) {
			return false
		}
	}
	return true
}

// ImageTransferHeader encodes only the length prefix and metadata. A nil
// target selects export or validation. Apply always includes the target.
func ImageTransferHeader(artifact ImageArtifact, target *string) ([]byte, error) {
	if !artifact.validTransfer() || (target != nil && !utf8.ValidString(*target)) {
		return nil, errors.New("invalid image transfer metadata")
	}
	raw, err := json.Marshal(imageTransferMetadata{Artifact: artifact, Target: target})
	if err != nil {
		return nil, err
	}
	if len(raw) > MaxServiceRequestBody {
		return nil, errors.New("image transfer metadata too large")
	}
	header := make([]byte, 4, 4+len(raw))
	binary.BigEndian.PutUint32(header, uint32(len(raw)))
	return append(header, raw...), nil
}

// ReadImageTransferHeader checks the declared length and leaves r at the
// first archive byte. The consumer verifies the exact byte count and hash.
func ReadImageTransferHeader(r io.Reader, contentLength int64, apply bool) (ImageArtifact, string, error) {
	var prefix [4]byte
	if contentLength <= 4 || contentLength > 4+MaxServiceRequestBody+MaxImageArtifactBytes {
		return ImageArtifact{}, "", errors.New("invalid image transfer length")
	}
	if _, err := io.ReadFull(r, prefix[:]); err != nil {
		return ImageArtifact{}, "", err
	}
	size := int64(binary.BigEndian.Uint32(prefix[:]))
	remaining := contentLength - 4 - size
	if size == 0 || size > MaxServiceRequestBody || remaining <= 0 || remaining > MaxImageArtifactBytes {
		return ImageArtifact{}, "", errors.New("invalid image transfer lengths")
	}
	raw := make([]byte, size)
	if _, err := io.ReadFull(r, raw); err != nil {
		return ImageArtifact{}, "", err
	}
	if !ValidUnicodeJSON(raw) {
		return ImageArtifact{}, "", errors.New("invalid image transfer JSON")
	}
	fields := ExactJSONFields(raw, "artifact", "target")
	var target string
	if (fields["target"] != nil) != apply || (apply && json.Unmarshal(fields["target"], &target) != nil) {
		return ImageArtifact{}, "", errors.New("invalid image transfer target")
	}
	var a ImageArtifact
	if err := decodeProjectionFields(fields["artifact"], &a, "ref", "digest", "sha256", "size", "capabilities"); err != nil {
		return ImageArtifact{}, "", err
	}
	if !a.validTransfer() || a.Size != remaining {
		return ImageArtifact{}, "", errors.New("invalid image transfer artifact")
	}
	return a, target, nil
}

// ValidUnicodeJSON checks JSON syntax and rejects invalid UTF-8 and unpaired
// surrogate escapes that encoding/json would silently replace.
func ValidUnicodeJSON(data []byte) bool {
	if !utf8.Valid(data) || !json.Valid(data) {
		return false
	}
	codeUnit := func(hex []byte) rune {
		n, _ := strconv.ParseUint(string(hex), 16, 16)
		return rune(n)
	}
	for i := 0; i < len(data); i++ {
		if data[i] != '\\' {
			continue
		}
		i++
		if data[i] != 'u' {
			continue
		}
		first := codeUnit(data[i+1 : i+5])
		i += 4
		if !utf16.IsSurrogate(first) {
			continue
		}
		if i+6 >= len(data) || string(data[i+1:i+3]) != `\u` || utf16.DecodeRune(first, codeUnit(data[i+3:i+7])) == utf8.RuneError {
			return false
		}
		i += 6
	}
	return true
}
