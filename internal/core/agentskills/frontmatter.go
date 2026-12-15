package agentskills

import "github.com/alekzonder/tariboy/tbox/imagekit"

func parseFrontmatter(body []byte) (Metadata, error) {
	name, description, err := imagekit.SkillMeta(body)
	return Metadata{Name: name, Description: description}, err
}
