package commands

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/alekzonder/tariboy/internal/api"
	"github.com/alekzonder/tariboy/internal/operations"
	"github.com/alekzonder/tariboy/internal/registry"
	"github.com/alekzonder/tariboy/internal/stores"
)

// autoBuildInitiator marks the image.build calls of the Store automatic build
// cycle. Such a build of a Store selector uses only the HEAD commit and the
// skills its locks pin.
const autoBuildInitiator = "auto"

// buildStoreImage keeps the selected source and its catalog lock through
// publication. Inherited prompt paths can still point into a HEAD export.
func buildStoreImage(ctx context.Context, c *registry.Ctx, params imageBuildParams, automatic bool, log *operations.Log) (ImageBuildResult, error) {
	if automatic {
		log.Printf("export the HEAD commit of Store image %s", params.selector)
	} else {
		log.Printf("prepare Store image %s", params.selector)
	}
	held, err := storeCatalog(c).OpenImageSource(ctx, params.selector, automatic)
	if err != nil {
		return ImageBuildResult{}, storeImageSourceError(err)
	}
	defer held.Close()
	params.path = held.Path
	if params.name == "" {
		params.name = held.Name
	}
	if automatic {
		params.gitCommit, params.lockDigest = held.Commit, held.LockDigest
		log.Printf("commit %s, lock digest %s", params.gitCommit, params.lockDigest)
	}
	return buildImageSource(ctx, c, params, held, log)
}

func storeImageSourceError(err error) error {
	if _, ok := errors.AsType[*stores.ImagefileError](err); ok {
		return api.UserError{Code: "bad_imagefile", Msg: err.Error()}
	}
	return storeError(err)
}

// autoBuildError starts the message of an automatic build failure with the
// Store and image it concerns.
func autoBuildError(selector string, err error) error {
	store, name, _ := strings.Cut(selector, "/")
	prefix := fmt.Sprintf("Store %s image %s: ", store, name)
	if userErr, ok := errors.AsType[api.UserError](err); ok {
		userErr.Msg = prefix + userErr.Msg
		return userErr
	}
	return fmt.Errorf("%s%w", prefix, err)
}
