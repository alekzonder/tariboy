package commands

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/operations"
	"github.com/alekzonder/tariboy/internal/core/registry"
	modproto "github.com/alekzonder/tariboy/sdk/protocol"
)

// autoBuildInitiator marks the image.build calls of the Store automatic build
// cycle. Such a build of a Store selector uses only the HEAD commit and the
// skills its locks pin.
const autoBuildInitiator = "auto"

// buildStoreImage keeps the selected source and its catalog lock through
// publication. Inherited prompt paths can still point into a HEAD export.
func buildStoreImage(ctx context.Context, c *registry.Ctx, params imageBuildParams, automatic bool, log *operations.Log) (ImageBuildResult, error) {
	if c.StoreSources == nil {
		return ImageBuildResult{}, errStoresUnavailable
	}
	open := c.StoreSources.OpenImage
	if automatic {
		open = c.StoreSources.OpenAuto
		log.Printf("export the HEAD commit of Store image %s", params.selector)
	} else {
		log.Printf("prepare Store image %s", params.selector)
	}
	held, err := open(ctx, params.selector)
	if err != nil {
		return ImageBuildResult{}, storeSourceError(err)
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

var errStoresUnavailable = api.UserError{Status: http.StatusServiceUnavailable, Code: modproto.CodeModuleUnavailable, Msg: "module stores is unavailable"}

// Retain the catalog's public diagnostics. A missing reply or a broken stream
// cannot establish a usable source. Keep transport details out of the operation.
func storeSourceError(err error) error {
	se, ok := errors.AsType[*modproto.ServiceError](err)
	if !ok || modproto.IsModuleUnavailable(err) {
		return errStoresUnavailable
	}
	if se.Status >= 500 {
		return errors.New("internal error")
	}
	return api.UserError{Status: se.Status, Code: se.Code, Msg: se.Msg, Data: se.Data}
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
