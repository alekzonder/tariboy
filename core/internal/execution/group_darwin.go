package execution

// launchd reaps orphaned zombies. An existing group remains fenced.
func liveGroup(int) (bool, error) { return true, nil }
