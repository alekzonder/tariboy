package imagekit

import (
	"github.com/alekzonder/tariboy/next/libs/imagekit/paths"
	"github.com/alekzonder/tariboy/next/libs/imagekit/stores"
)

type StoreRegistration = stores.Store

const (
	StoreGit = stores.KindGit
	StoreDir = stores.KindDir
	StoreURL = stores.KindURL
)

// StoreRegistry opens the file catalog rooted at the Stores work directory.
func StoreRegistry(workdir string) stores.Registry {
	return stores.Registry{Home: paths.Home(workdir)}
}

func IsArchiveURL(source string) bool { return stores.IsArchiveURL(source) }
