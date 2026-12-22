package imgstore

import (
	"fmt"
	"regexp"
	"strings"
)

var (
	namePattern   = regexp.MustCompile(`^[a-z0-9]+([._-]+[a-z0-9]+)*$`)
	tagPattern    = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
	digestPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)
	hostPattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]*:[0-9]{1,5}$`)
)

type Ref struct{ Name, Tag string }

func (r Ref) String() string { return r.Name + ":" + r.Tag }

func ParseRef(s string) (Ref, error) {
	name, tag := s, "latest"
	if i := strings.LastIndexByte(s, ':'); i > strings.LastIndexByte(s, '/') {
		name, tag = s[:i], s[i+1:]
	}
	if err := CheckName(name); err != nil {
		return Ref{}, err
	}
	if err := CheckTag(tag); err != nil {
		return Ref{}, err
	}
	return Ref{name, tag}, nil
}

func ParseExistingRef(s string) (Ref, error) { return ParseRef(s) }
func CheckExistingName(s string) error       { return CheckName(s) }

func CheckName(name string) error {
	if len(name) > 240 {
		return fmt.Errorf("image name too long")
	}
	parts := strings.Split(name, "/")
	for i, p := range parts {
		if i == 0 && len(parts) > 1 && hostPattern.MatchString(p) {
			continue
		}
		if !namePattern.MatchString(p) {
			return fmt.Errorf("invalid image name %q: expected lowercase repository components", name)
		}
	}
	return nil
}
func CheckTag(tag string) error {
	if !tagPattern.MatchString(tag) {
		return fmt.Errorf("invalid image tag %q", tag)
	}
	return nil
}

// RegistryRef distinguishes fully qualified registry names from local repositories.
func RegistryRef(ref string) bool {
	h, _, ok := strings.Cut(ref, "/")
	return ok && (strings.ContainsAny(h, ".:") || h == "localhost")
}
