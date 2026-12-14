package imagecontract

import "regexp"

var namePattern = regexp.MustCompile(`^[a-z0-9._-]+$`)

// ValidName checks a single image or Store name. Image tags also allow SemVer.
func ValidName(name string) bool {
	return name != "." && name != ".." && namePattern.MatchString(name)
}
