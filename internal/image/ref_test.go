package image

import "testing"

func TestParseRef(t *testing.T) {
	r, err := ParseRef("foo")
	if err != nil || r.Name != "foo" || r.Tag != "latest" {
		t.Fatalf("r=%+v err=%v", r, err)
	}
	r, err = ParseRef("foo-bar.1:v2_0")
	if err != nil || r.Name != "foo-bar.1" || r.Tag != "v2_0" {
		t.Fatalf("r=%+v err=%v", r, err)
	}
	if got := r.String(); got != "foo-bar.1:v2_0" {
		t.Fatalf("String() = %q", got)
	}
	for _, bad := range []string{"", "Foo", "a:B", "a b", "a:", ":t", "a/b"} {
		if _, err := ParseRef(bad); err == nil {
			t.Fatalf("ParseRef(%q) accepted", bad)
		}
	}
}

func TestParseRefRejectsDotPathComponents(t *testing.T) {
	for _, bad := range []string{".", "..", "..:x", ".:x", "a:..", "a:."} {
		if _, err := ParseRef(bad); err == nil {
			t.Errorf("ParseRef(%q) accepted a name or tag that is a path component", bad)
		}
	}
	for _, good := range []string{".a", "a..b:v1", "a:.x"} {
		if _, err := ParseRef(good); err != nil {
			t.Errorf("ParseRef(%q) = %v", good, err)
		}
	}
}

func TestParseRefSimpleNamesAndVersionTags(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"foo..bar", "...", "_", "-", ".a", "1.2.3"} {
		if ref, err := ParseRef(name + ":" + name); err != nil || ref != (Ref{Name: name, Tag: name}) {
			t.Errorf("name and tag %q = %+v, %v", name, ref, err)
		}
	}
	const version = "1.2.3-RC.1+build.7"
	if ref, err := ParseRef("a:" + version); err != nil || ref.Tag != version {
		t.Errorf("version tag = %+v, %v", ref, err)
	}
	for _, bad := range []string{version, "a:1.2.3+", "a:1.2.3+bad_meta", "a:b:c", "a\\b", "a:x/y"} {
		if _, err := ParseRef(bad); err == nil {
			t.Errorf("ParseRef(%q) accepted", bad)
		}
	}
}
