// Package imageref parses image names and tags without the image publisher.
package imageref

import (
	"fmt"
	"strings"

	"github.com/alekzonder/tariboy/internal/imagecontract"
	"github.com/alekzonder/tariboy/internal/imagefile"
	"github.com/alekzonder/tariboy/internal/refstore"
)

type Ref struct {
	Name string
	Tag  string
}

func ParseRef(s string) (Ref, error) {
	name, tag := s, "latest"
	if i := strings.LastIndex(s, ":"); i >= 0 {
		name, tag = s[:i], s[i+1:]
	}
	if !imagecontract.ValidName(name) || refstore.CheckName(name) != nil {
		return Ref{}, fmt.Errorf("invalid image name %q (allowed: a-z 0-9 . _ -)", name)
	}
	if (!imagecontract.ValidName(tag) && imagefile.ValidateImageVersion(tag) != nil) || refstore.CheckName(tag) != nil {
		return Ref{}, fmt.Errorf("invalid image tag %q (allowed: a-z 0-9 . _ -, or a SemVer version)", tag)
	}
	return Ref{Name: name, Tag: tag}, nil
}

func (r Ref) String() string { return r.Name + ":" + r.Tag }
