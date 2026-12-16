package protocol

// TeamAgentSpec contains only the settings shared by team export and import.
type TeamAgentSpec struct {
	Name         string   `json:"name"`
	Image        string   `json:"image"`
	Cwd          string   `json:"cwd"`
	Harness      string   `json:"harness"`
	Model        string   `json:"model"`
	Effort       string   `json:"effort"`
	Interactive  bool     `json:"interactive"`
	Capabilities []string `json:"capabilities"`
	TimeoutS     int      `json:"timeout_s"`
}

type TeamSnapshotRequest struct {
	Name string `json:"name"`
}

type TeamMember struct {
	TeamAgentSpec
	Enabled bool `json:"enabled"`
}

type TeamSnapshotResult struct {
	Lead    string       `json:"lead"`
	Members []TeamMember `json:"members"`
}

const MaxTeamImageRefs = 512

type TeamImagesRequest struct {
	Refs []string `json:"refs"`
}

type TeamImagesResult struct {
	Available []bool `json:"available"`
}

type TeamCreateGroupRequest struct {
	Name string `json:"name"`
	Lead string `json:"lead"`
}

type TeamCreateGroupResult struct {
	Name string `json:"name"`
}

type TeamRunAgentRequest struct {
	TeamAgentSpec
	Group string `json:"group"`
}

type TeamRunAgentResult struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
}

// Empty settings are meaningful. A write must supply every field so a
// truncated request cannot silently run an agent with default settings.
func (r *TeamRunAgentRequest) UnmarshalJSON(data []byte) error {
	type request TeamRunAgentRequest
	return decodeProjectionFields(data, (*request)(r), "name", "image", "group", "cwd", "harness", "model", "effort", "interactive", "capabilities", "timeout_s")
}

func (r *TeamCreateGroupRequest) UnmarshalJSON(data []byte) error {
	type request TeamCreateGroupRequest
	return decodeProjectionFields(data, (*request)(r), "name", "lead")
}
