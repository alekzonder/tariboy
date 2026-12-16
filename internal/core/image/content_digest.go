package image

import "github.com/alekzonder/tariboy/libs/imagekit"

func contentDigest(members map[string]portableImageMember) (string, error) {
	files := make([]imagekit.Member, 0, len(members))
	for name, m := range members {
		files = append(files, imagekit.Member{Name: name, Mode: m.mode, Body: m.body})
	}
	return imagekit.ContentDigest(files)
}
