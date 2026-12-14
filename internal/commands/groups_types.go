package commands

// Response types of the group.go commands. Each command declares
// its type with registry.WithResult, which derives the OpenAPI result schema
// from it.

// GroupView is one group's lead, members, mail address and shared directory
// (group.inspect, group.create, group.rename, group.lead.set). Broadcast is
// the group:<name> address a letter to every other member is sent to.
type GroupView struct {
	Name      string   `json:"name"`
	Lead      string   `json:"lead"`
	Members   []string `json:"members"`
	Broadcast string   `json:"broadcast"`
	SharedDir string   `json:"shared_dir"`
}

// groupViewFrom reads the map the group control returns.
func groupViewFrom(m map[string]any) GroupView {
	view := GroupView{}
	view.Name, _ = m["name"].(string)
	view.Lead, _ = m["lead"].(string)
	view.Members, _ = m["members"].([]string)
	view.Broadcast, _ = m["broadcast"].(string)
	view.SharedDir, _ = m["shared_dir"].(string)
	return view
}

// GroupRow is one group in the group.ls list; Members counts its agents.
type GroupRow struct {
	Name    string `json:"name"`
	Lead    string `json:"lead"`
	Members int    `json:"members"`
}

// GroupList is the group.ls result.
type GroupList struct {
	Groups []GroupRow `json:"groups"`
	Count  int        `json:"count"`
}

// GroupRemoveResult is the group.rm result.
type GroupRemoveResult struct {
	Removed string `json:"removed"`
	Volumes bool   `json:"volumes"`
}

// GroupAssignment is an agent's group after group.assign or group.member.rm;
// an empty group means the agent left it.
type GroupAssignment struct {
	Agent string `json:"agent"`
	Group string `json:"group"`
}
