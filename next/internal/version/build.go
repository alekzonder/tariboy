package version

// Set by make. Version remains the numeric release used by clients and updates.
var (
	channel    = "dev"
	revision   string
	commitTime string
	dirty      string
)

type Build struct {
	Channel    string `json:"channel"`
	Revision   string `json:"revision"`
	CommitTime string `json:"commit_time"`
	Dirty      bool   `json:"dirty"`
}

func Current() Build {
	return Build{channel, revision, commitTime, dirty == "true"}
}

func (b Build) Display(v string) string {
	if b.Channel == "" || b.Channel == "release" || b.Revision == "" {
		return v
	}
	short := b.Revision[:min(8, len(b.Revision))]
	if b.Dirty {
		short += "-dirty"
	}
	return v + " (" + b.Channel + " " + short + ")"
}
