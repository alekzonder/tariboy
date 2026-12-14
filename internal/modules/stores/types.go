package stores

import "github.com/alekzonder/tariboy/internal/stores"

// Response types of the Store commands. Each command declares its type
// with modkit.WithResult, which derives the OpenAPI result schema from it.
// The stores package types are copied under a Store prefix, so their component
// names cannot collide with another domain's.

// StoreView is a registered Store: its name, the source it was added from, the
// local directory it is read from, the ref a Git Store is checked out at ("" is
// the default branch) and the checked-out commit ("" without Git) (store.add,
// store.list).
type StoreView stores.Store

// StoreImageView is one image of a Store and the state of its local build.
type StoreImageView stores.StoreImage

// StoreWorkflowView is one workflow of a Store.
type StoreWorkflowView stores.StoreWorkflow

// StoreAutoBuild is a Store's automatic refresh and build policy. An
// interval of 0 disables it. Results holds the last automatic build attempt
// of each selected image.
type StoreAutoBuild struct {
	IntervalMinutes int               `json:"interval_minutes"`
	Images          []string          `json:"images"`
	Results         []StoreAutoResult `json:"results"`
}

// StoreAutoResult is the last automatic build attempt of one Store image: when
// it ran, the selector and image_version it built, and its error, empty after
// a success.
type StoreAutoResult stores.AutoResult

// StoreDetail is a Store with its images, workflows and automatic build policy
// (store.show, store.refresh, store.auto, store.ref).
type StoreDetail struct {
	Name      string              `json:"name"`
	Source    string              `json:"source"`
	Path      string              `json:"path"`
	Ref       string              `json:"ref"`
	Commit    string              `json:"commit"`
	Images    []StoreImageView    `json:"images"`
	Workflows []StoreWorkflowView `json:"workflows"`
	Auto      StoreAutoBuild      `json:"auto"`
}

// StoreRemoveResult is the result of store.remove.
type StoreRemoveResult struct {
	Removed bool `json:"removed"`
}

func storeDetail(d stores.Detail) StoreDetail {
	return StoreDetail{
		Name: d.Name, Source: d.Source, Path: d.Path, Ref: d.Ref, Commit: d.Commit,
		Images:    convertSlice(d.Images, func(i stores.StoreImage) StoreImageView { return StoreImageView(i) }),
		Workflows: convertSlice(d.Workflows, func(w stores.StoreWorkflow) StoreWorkflowView { return StoreWorkflowView(w) }),
		Auto: StoreAutoBuild{
			IntervalMinutes: d.Auto.IntervalMinutes, Images: d.Auto.Images,
			Results: convertSlice(d.Auto.Results, func(r stores.AutoResult) StoreAutoResult { return StoreAutoResult(r) }),
		},
	}
}

// Always encode an empty Store collection as [].
func convertSlice[T, U any](in []T, convert func(T) U) []U {
	out := make([]U, len(in))
	for i, item := range in {
		out[i] = convert(item)
	}
	return out
}
