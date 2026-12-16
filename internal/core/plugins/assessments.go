package plugins

// PinnedAssessments reports whether the host supplied this declaration.
func (m Manifest) PinnedAssessments() bool {
	return m.pinnedAssessments && m.Name == "assessments"
}
