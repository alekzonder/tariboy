package plugins

import _ "embed"

//go:embed assessments-manifest.json
var assessmentsManifest []byte

// AssessmentsManifest supplies the host's declaration even if an installed
// executable is unavailable. The read grant never travels in plugin.json.
func AssessmentsManifest(version string) (Manifest, error) {
	m, err := ParseManifest(assessmentsManifest)
	m.Version = version
	m.pinnedAssessments = err == nil
	return m, err
}

// PinnedAssessments reports whether the host supplied this declaration.
func (m Manifest) PinnedAssessments() bool {
	return m.pinnedAssessments && m.Name == "assessments"
}
