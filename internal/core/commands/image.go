package commands

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/alekzonder/tariboy/internal/core/agentskills"
	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/imageprovenance"
	"github.com/alekzonder/tariboy/internal/core/imagesnapshot"
	"github.com/alekzonder/tariboy/internal/core/imagesource"
	"github.com/alekzonder/tariboy/internal/core/modulecaps"
	"github.com/alekzonder/tariboy/internal/core/modulehost"
	"github.com/alekzonder/tariboy/internal/core/operations"
	"github.com/alekzonder/tariboy/internal/core/registry"
	"github.com/alekzonder/tariboy/internal/core/storesource"
	"github.com/alekzonder/tariboy/internal/image"
	"github.com/alekzonder/tariboy/internal/imagefile"
	"github.com/alekzonder/tariboy/internal/paths"
	"github.com/alekzonder/tariboy/internal/tidy"
	"github.com/alekzonder/tariboy/libs/imagekit"
)

var gitCommitPattern = regexp.MustCompile(`^[0-9a-fA-F]{7,64}$`)

func imageStore(c *dispatch.Ctx) *image.Store {
	return &image.Store{Dir: paths.Paths{Base: c.BaseDir}.ImagesDir()}
}

func imageCapabilityResolver(c *dispatch.Ctx, modulesDir string) modulecaps.ExternalResolver {
	if c.Store == nil {
		return modulehost.ResolveInstalledMetadata(modulesDir)
	}
	return modulehost.ResolveEnabledInstalledMetadata(modulesDir, modulehost.NewStore(c.Store, time.Now))
}

func imageBuild() dispatch.Command {
	return registry.WithResult[OperationStarted](dispatch.Command{
		Path:        "image.build",
		AbsPathArgs: []string{"path"},
		Summary:     "Start a background build of an agent image from a Tariboyfile.yaml",
		Help:        "The daemon builds the image as an operation. The CLI prints the operation log until the build ends, then the result; --detach prints only the operation id. An optional ROLE.md next to Tariboyfile.yaml goes into the manifest field role (up to 500 characters; a longer file fails the build). It is not inherited through extends and never enters the prompt.",
		Args: append([]registry.Arg{
			{Name: "source", Type: registry.String, Help: "Store selector (store/image)"},
			{Name: "name", Flag: "name", Type: registry.String, Help: "target image name"},
			{Name: "tag", Flag: "tag", Type: registry.String, Repeatable: true, Help: "target image tag (default image_version and latest, or only latest when absent)"},
			{Name: "path", Flag: "path", Type: registry.String, Help: "Tariboyfile.yaml or its directory"},
			{Name: "repository-id", Flag: "repository-id", Type: registry.String, Help: "source repository ID"},
			{Name: "git-commit", Flag: "git-commit", Type: registry.String, Help: "source Git commit"},
			{Name: "force", Flag: "force", Type: registry.Bool, Help: "publish even when the image_version already exists with other content; the old archive stays under its digest"},
		}, operationStartArgs()...),
		HTTP:  &registry.HTTPRoute{Method: http.MethodPost, Path: "/api/images/build"},
		Local: cliOnly,
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			params, err := parseImageBuildParams(p.Params)
			if err != nil {
				return nil, err
			}
			if params.selector == "" {
				if params.name, params.tags, err = resolveImageBuildName(params.name, params.tags); err != nil {
					return nil, err
				}
				if _, err := canonicalSourceDir(params.path); err != nil {
					return nil, api.UserError{Code: "bad_source_path", Msg: err.Error(), Status: http.StatusBadRequest}
				}
			}
			if c.Store == nil {
				return nil, api.UserError{Code: "build_failed", Msg: "image metadata store is unavailable"}
			}
			spec := operations.Spec{Kind: "image.build", Title: imageBuildTitle(params), Initiator: p.String("initiator"), Params: params.record()}
			return startOperation(c, p, spec, func(ctx context.Context, log *operations.Log) (any, error) {
				return runImageBuild(ctx, c, params, log)
			})
		},
	})
}

// runImageBuild builds the image of params; ctx is the operation's context.
func runImageBuild(ctx context.Context, c *dispatch.Ctx, params imageBuildParams, log *operations.Log) (ImageBuildResult, error) {
	if params.selector == "" {
		return buildImageSource(ctx, c, params, nil, log)
	}
	automatic := params.initiator == autoBuildInitiator
	result, err := buildStoreImage(ctx, c, params, automatic, log)
	if automatic && err != nil {
		return ImageBuildResult{}, autoBuildError(params.selector, err)
	}
	return result, err
}

// imageBuildTitle names an image build in the operations list.
func imageBuildTitle(params imageBuildParams) string {
	target := params.selector
	if target == "" {
		target = params.name
		if len(params.tags) > 0 {
			target += ":" + strings.Join(params.tags, ",")
		}
	}
	return "image build " + target
}

// record returns the build parameters an operation shows.
func (params imageBuildParams) record() map[string]string {
	out := map[string]string{}
	for key, value := range map[string]string{
		"source": params.selector, "name": params.name, "tag": strings.Join(params.tags, ","), "path": params.path,
		"repository-id": params.repositoryID, "git-commit": params.gitCommit,
	} {
		if value != "" {
			out[key] = value
		}
	}
	if params.force {
		out["force"] = "true"
	}
	return out
}

// imageBuildParams holds the checked request parameters of image.build.
type imageBuildParams struct {
	selector, name, path    string
	tags                    []string
	repositoryID, gitCommit string
	// lockDigest is set only by an automatic Store build.
	lockDigest string
	force      bool
	initiator  string
}

// parseImageBuildParams checks the request parameters of image.build. It
// reads no store and no file.
func parseImageBuildParams(p registry.Params) (imageBuildParams, error) {
	params := imageBuildParams{
		selector:     strings.TrimSpace(p.String("source")),
		name:         p.String("name"),
		path:         p.String("path"),
		repositoryID: strings.TrimSpace(p.String("repository-id")),
		gitCommit:    strings.TrimSpace(p.String("git-commit")),
		force:        p.Bool("force"),
		initiator:    p.String("initiator"),
	}
	if params.selector != "" && strings.TrimSpace(params.path) != "" {
		return imageBuildParams{}, api.UserError{Code: "bad_source", Msg: "source and path are mutually exclusive", Status: http.StatusBadRequest}
	}
	if params.selector == "" && strings.TrimSpace(params.path) == "" {
		return imageBuildParams{}, api.UserError{Code: "missing_path", Msg: "image source path is required", Status: http.StatusBadRequest}
	}
	params.tags = p.Strings("tag")
	if (params.repositoryID == "") != (params.gitCommit == "") || (params.gitCommit != "" && !gitCommitPattern.MatchString(params.gitCommit)) {
		return imageBuildParams{}, api.UserError{Code: "bad_provenance", Msg: "repository-id and a 7-64 character hexadecimal git-commit must be provided together", Status: http.StatusBadRequest}
	}
	return params, nil
}

// resolveImageBuildName returns the target image name and tags.
func resolveImageBuildName(name string, tags []string) (string, []string, error) {
	// Accept the pre-v2 direct-handler shape during the schema-v1
	// compatibility window. Registry-driven callers must pass --name.
	if name == "" && len(tags) == 1 && tags[0] != "" {
		if legacy, legacyErr := image.ParseRef(tags[0]); legacyErr == nil {
			name, tags = legacy.Name, []string{legacy.Tag}
		}
	}
	if name == "" {
		return "", nil, api.UserError{Code: "missing_name", Msg: "image name is required", Status: http.StatusBadRequest}
	}
	return name, tags, nil
}

type imageBuildPlan struct {
	sourceCWD   string
	extends     []string
	refs        []image.Ref
	defaultTags bool
}

// preflightImageBuild validates the target before installing any skills.
func preflightImageBuild(c *dispatch.Ctx, params imageBuildParams, log *operations.Log) (imageBuildPlan, error) {
	sourceCWD, sourceErr := canonicalSourceDir(params.path)
	if sourceErr != nil {
		return imageBuildPlan{}, api.UserError{Code: "bad_source_path", Msg: sourceErr.Error(), Status: http.StatusBadRequest}
	}
	log.Printf("parse %s", filepath.Join(sourceCWD, imagefile.DefaultFilename))
	parsed, err := imagefile.ParseV2(sourceCWD)
	if err != nil {
		return imageBuildPlan{}, api.UserError{Code: "bad_imagefile", Msg: err.Error()}
	}
	refs, defaultTags, err := imageBuildRefs(params.name, params.tags, parsed)
	if err != nil {
		return imageBuildPlan{}, err
	}
	// Migration walks every image name; MigrateOnce takes the store lock for
	// it once. The publication later takes only the lock of the name it builds.
	if err := imageStore(c).MigrateOnce(); err != nil {
		return imageBuildPlan{}, api.UserError{Code: "build_failed", Msg: err.Error()}
	}
	return imageBuildPlan{sourceCWD: sourceCWD, extends: parsed.Extends, refs: refs, defaultTags: defaultTags}, nil
}

func buildImageSource(ctx context.Context, c *dispatch.Ctx, params imageBuildParams, held *storesource.Source, log *operations.Log) (ImageBuildResult, error) {
	plan, err := preflightImageBuild(c, params, log)
	if err != nil {
		return ImageBuildResult{}, err
	}
	buildDir := plan.sourceCWD
	modulesDir := paths.Paths{Base: c.BaseDir}.ModulesDir()
	if held != nil {
		out := log.Writer("")
		buildDir, err = held.Prepare(ctx, out)
		out.Close()
		if err != nil {
			return ImageBuildResult{}, storeSourceError(err)
		}
	} else {
		layers, errLayers := imagefile.Layers(buildDir)
		if errLayers != nil {
			return ImageBuildResult{}, api.UserError{Code: "bad_imagefile", Msg: errLayers.Error()}
		}
		var cleanup func()
		out := log.Writer("")
		buildDir, cleanup, err = imagefile.StageLocks(ctx, layers, imageBuildRoot(c), c.BaseDir, out, nil)
		out.Close()
		if err != nil {
			return ImageBuildResult{}, api.UserError{Code: "bad_imagefile", Msg: err.Error()}
		}
		defer cleanup()
	}
	if held == nil && len(plan.extends) > 0 {
		log.Printf("assemble the extends chain: %s", strings.Join(plan.extends, ", "))
		assembled, removeAssembled, err := imagefile.Assemble(buildDir, imageBuildRoot(c), imagefile.ResolveRoots{Modules: modulesDir})
		if err != nil {
			return ImageBuildResult{}, api.UserError{Code: "bad_imagefile", Msg: err.Error()}
		}
		defer removeAssembled()
		buildDir = assembled
	}
	source, err := captureImageBuild(c, params, plan, buildDir, log)
	if err != nil {
		return ImageBuildResult{}, err
	}
	if held != nil && held.Commit != "" {
		// Record the working copy for a temporary automatic export.
		source.sourceCWD = held.SourcePath
	}
	source.held = held
	if err := source.check(ctx); err != nil {
		return ImageBuildResult{}, err
	}
	return publishImage(ctx, c, params, source, log)
}

// imageBuildSource is the frozen source an image is built from.
type imageBuildSource struct {
	imageBuildPlan
	held      *storesource.Source
	snapshots *imagesnapshot.Store
	frozen    imagesnapshot.FrozenSource
	parsed    *imagefile.V2
}

func (s imageBuildSource) check(ctx context.Context) error {
	if s.held != nil && s.held.Check(ctx) != nil {
		return errStoresUnavailable
	}
	return nil
}

// captureImageBuild freezes the prepared directory. Keep the assembly and
// any exported files it references available through publication.
func captureImageBuild(c *dispatch.Ctx, params imageBuildParams, plan imageBuildPlan, buildDir string, log *operations.Log) (imageBuildSource, error) {
	parsed, err := imagefile.ParseV2(buildDir)
	if err != nil {
		return imageBuildSource{}, api.UserError{Code: "bad_imagefile", Msg: err.Error()}
	}
	log.Printf("freeze a snapshot of the source")
	snapshotStore := imageSnapshotStore(c)
	frozen, err := snapshotStore.Freeze(buildDir, parsed.Skills...)
	if err != nil {
		return imageBuildSource{}, api.UserError{Code: "bad_source_path", Msg: err.Error(), Status: http.StatusBadRequest}
	}
	frozenDir, err := snapshotStore.OpenFrozen(frozen)
	if err != nil {
		return imageBuildSource{}, api.UserError{Code: "bad_source_path", Msg: err.Error(), Status: http.StatusBadRequest}
	}
	parsed, err = imagefile.ParseV2(frozenDir)
	if err != nil {
		return imageBuildSource{}, api.UserError{Code: "bad_imagefile", Msg: err.Error()}
	}
	if plan.defaultTags {
		plan.refs, _, err = imageBuildRefs(params.name, params.tags, parsed)
		if err != nil {
			return imageBuildSource{}, err
		}
	}
	return imageBuildSource{imageBuildPlan: plan, snapshots: snapshotStore, frozen: frozen, parsed: parsed}, nil
}

// versionConflict maps an image.VersionConflictError to its API error.
func versionConflict(err error) (api.UserError, bool) {
	var conflict *image.VersionConflictError
	if !errors.As(err, &conflict) {
		return api.UserError{}, false
	}
	return api.UserError{Code: "image_version_conflict", Msg: conflict.Error(), Status: http.StatusConflict}, true
}

// publishImage builds the image from source, moves every requested tag onto
// it and records its provenance in one transaction. A failure restores the
// previous images.
func publishImage(ctx context.Context, c *dispatch.Ctx, params imageBuildParams, source imageBuildSource, log *operations.Log) (ImageBuildResult, error) {
	refs := source.refs
	modulesDir := paths.Paths{Base: c.BaseDir}.ModulesDir()
	resolver := imageCapabilityResolver(c, modulesDir)
	builtAt := time.Now()
	clock := func() time.Time { return builtAt }
	var result ImageBuildResult
	// Every ref of one build shares the image name. preflightImageBuild has
	// already migrated the store.
	log.Printf("wait for the lock of image %s", refs[0].Name)
	err := imageStore(c).WithRefLock(refs[0].Name, func() error {
		if err := source.check(ctx); err != nil {
			return err
		}
		log.Printf("build layers of %s", refs[0])
		store := imageStore(c)
		publication, err := store.BeginPublication(refs)
		if err != nil {
			return api.UserError{Code: "build_failed", Msg: err.Error()}
		}
		restore := func(code string, cause error) error {
			if restoreErr := publication.Restore(); restoreErr != nil {
				return api.UserError{Code: code, Msg: fmt.Sprintf("%v; restore images: %v", cause, restoreErr)}
			}
			if ue, ok := errors.AsType[api.UserError](cause); ok {
				return ue
			}
			return api.UserError{Code: code, Msg: cause.Error()}
		}
		// One build produces one ref; every requested tag is moved onto it,
		// so a versioned tag and latest always name the same content.
		man, replaced, err := image.BuildV2Publish(source.parsed, imagefile.ResolveRoots{Modules: modulesDir, SourceSkills: source.frozen.SourceSkills}, refs[0], store, clock, resolver, image.PublishOptions{Force: params.force})
		if ue, ok := versionConflict(err); ok {
			return ue // a refused version publishes nothing, so there is nothing to restore
		}
		if err != nil {
			return restore("build_failed", err)
		}
		log.Printf("built %s digest %s, %d layers", refs[0], man.Digest, len(man.Layers))
		if len(replaced) > 0 {
			log.Printf("image_version_forced ref=%s:%s version=%s old_digest=%s new_digest=%s initiator=%s", man.Name, man.ImageVersion, man.ImageVersion, strings.Join(replaced, ","), man.Digest, params.initiator)
		}
		for _, ref := range refs[1:] {
			log.Printf("tag %s", ref)
			if err := store.SetTag(ref, man.Digest); err != nil {
				return restore("build_failed", err)
			}
		}
		// Verify the source again after the last tag moves, before taking
		// the SQLite writer. Inside the transaction only check the local pin.
		if err := source.check(ctx); err != nil {
			return restore("build_failed", err)
		}
		log.Printf("record the provenance")
		results := make([]ImageBuilt, 0, len(refs))
		tx, err := c.Store.DB.BeginTx(context.Background(), nil)
		if err != nil {
			return restore("provenance_failed", err)
		}
		defer tx.Rollback()
		provenanceStore := imageprovenance.Store{DB: c.Store.DB}
		for _, ref := range refs {
			if _, err := source.snapshots.CaptureFrozenTx(context.Background(), tx, ref.String(), man.Digest, params.name, source.frozen, imagesource.Provenance{RepositoryID: params.repositoryID, GitCommit: params.gitCommit, LockDigest: params.lockDigest}); err != nil {
				return restore("provenance_failed", err)
			}
			if err := provenanceStore.UpsertTx(tx, imageprovenance.Record{Ref: ref.String(), Digest: man.Digest, SourceCWD: source.sourceCWD, BuiltAt: man.BuiltAt}); err != nil {
				return restore("provenance_failed", err)
			}
			results = append(results, ImageBuilt{Name: man.Name, Tag: ref.Tag, Digest: man.Digest, Layers: len(man.Layers)})
		}
		if source.held != nil && !source.held.Alive() {
			return restore("build_failed", errStoresUnavailable)
		}
		if err := tx.Commit(); err != nil {
			return restore("provenance_failed", err)
		}
		if len(results) == 1 || source.defaultTags {
			first := results[0]
			result = ImageBuildResult{Name: first.Name, Tag: first.Tag, Digest: first.Digest, Layers: &first.Layers}
		} else {
			result = ImageBuildResult{Images: results}
		}
		return nil
	})
	if err != nil {
		return ImageBuildResult{}, err
	}
	return result, nil
}

func imageBuildRefs(name string, tags []string, parsed *imagefile.V2) ([]image.Ref, bool, error) {
	refs, defaultTags, err := image.BuildRefs(name, tags, parsed.ImageVersion)
	switch {
	case err == nil:
		return refs, defaultTags, nil
	case errors.Is(err, image.ErrDuplicateTag):
		return nil, defaultTags, api.UserError{Code: "duplicate_tag", Msg: err.Error()}
	case errors.Is(err, image.ErrTagReserved):
		return nil, defaultTags, api.UserError{Code: "reserved_image", Msg: err.Error()}
	default:
		return nil, defaultTags, api.UserError{Code: "bad_ref", Msg: err.Error()}
	}
}

// imageBuildRoot holds the temporary directories an extends chain is
// assembled in.
func imageBuildRoot(c *dispatch.Ctx) string {
	return filepath.Join(c.BaseDir, "image-build")
}

func canonicalSourceDir(input string) (string, error) {
	abs, err := filepath.Abs(input)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		resolved = filepath.Dir(resolved)
	}
	return resolved, nil
}

func imageValidate() dispatch.Command {
	return registry.WithResult[ImageValidateResult](dispatch.Command{
		Path: "image.validate", Summary: "Validate an image source directory",
		AbsPathArgs: []string{"path"},
		Args: []registry.Arg{
			{Name: "name", Flag: "name", Type: registry.String, Required: true, Help: "target image name"},
			{Name: "tag", Flag: "tag", Type: registry.String, Default: "latest", Help: "target image tag"},
			{Name: "path", Flag: "path", Type: registry.String, Required: true, Help: "Tariboyfile.yaml or its directory"},
		},
		HTTP: &registry.HTTPRoute{Method: http.MethodPost, Path: "/api/images/validate"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			name, tag := p.String("name"), p.String("tag")
			if tag == "" {
				tag = "latest"
			}
			ref, refErr := image.ParseRef(name + ":" + tag)
			diagnostic := ""
			switch {
			case name == "":
				diagnostic = "image name is required"
			case refErr != nil:
				diagnostic = refErr.Error()
			case image.IsReserved(ref):
				diagnostic = "image " + ref.String() + " is managed by tariboyd"
			}
			if diagnostic != "" {
				return imageValidateFailure(0, []string{}, "name/tag", diagnostic), nil
			}
			parsed, err := imagefile.ParseV2(p.String("path"))
			if err == nil && len(parsed.Extends) > 0 {
				var cleanup func()
				var assembled string
				assembled, cleanup, err = imagefile.Assemble(parsed.Dir, imageBuildRoot(c), imagefile.ResolveRoots{Modules: paths.Paths{Base: c.BaseDir}.ModulesDir()})
				if err == nil {
					defer cleanup()
					parsed, err = imagefile.ParseV2(assembled)
				}
			}
			if err != nil {
				return imageValidateFailure(0, []string{}, "Tariboyfile.yaml", err.Error()), nil
			}
			layout := paths.Paths{Base: c.BaseDir}
			var moduleStore *modulehost.Store
			if c.Store != nil {
				moduleStore = modulehost.NewStore(c.Store, time.Now)
			}
			validated, validateErr := image.ValidateV2Detailed(parsed, imagefile.ResolveRoots{Modules: layout.ModulesDir()}, imageCapabilityResolver(c, layout.ModulesDir()))
			capabilityNames := make([]string, 0, len(parsed.Capabilities))
			for _, capability := range parsed.Capabilities {
				capabilityNames = append(capabilityNames, capability.Name)
			}
			if validateErr != nil {
				return imageValidateFailure(2, capabilityNames, "Tariboyfile.yaml", validateErr.Error()), nil
			}
			template := imagePromptTemplate(validated.Template)
			return ImageValidateResult{
				Valid: true, SchemaVersion: 2, Capabilities: capabilityNames, Skills: imageSkills(validated.Skills),
				Template:    ImageValidateTemplate{ImagePromptTemplate: &template},
				Diagnostics: []ImageDiagnostic{}, Warnings: v2ValidationWarnings(parsed, validated, moduleStore),
			}, nil
		},
	})
}

// imageValidateFailure is the image.validate result of an invalid source: one
// diagnostic, no skills and a null template.
func imageValidateFailure(schemaVersion int, capabilities []string, path, message string) ImageValidateResult {
	return ImageValidateResult{
		SchemaVersion: schemaVersion, Capabilities: capabilities, Skills: []ImageSkill{},
		Diagnostics: []ImageDiagnostic{{Path: path, Message: message}}, Warnings: []ImageDiagnostic{},
	}
}

func v2ValidationWarnings(source *imagefile.V2, validated image.ValidationV2, moduleStore *modulehost.Store) []ImageDiagnostic {
	warnings := []ImageDiagnostic{}
	hasIdentity, hasFinish := false, false
	staticForCapability := map[string]bool{}
	for i, entry := range validated.Template.Entries {
		if entry.Kind == "runtime" && entry.Runtime == "identity" {
			hasIdentity = true
		}
		if entry.Kind != "file" {
			continue
		}
		if filepath.IsAbs(entry.Source) {
			warnings = append(warnings, ImageDiagnostic{Path: fmt.Sprintf("prompts[%d]", i), Message: "absolute prompt path makes the original source host-bound"})
		}
		if entry.Size >= 128<<10 {
			warnings = append(warnings, ImageDiagnostic{Path: fmt.Sprintf("prompts[%d]", i), Message: "large static prompt may exceed an interactive harness argument limit"})
		}
		if strings.HasSuffix(filepath.ToSlash(entry.Source), "/loop/finish.md") {
			hasFinish = true
		}
		markStaticCapabilities(staticForCapability, entry.Source, source.Capabilities)
		if warning, stale := staticModuleVersionWarning(i, entry.Source, moduleStore); stale {
			warnings = append(warnings, warning)
		}
	}
	warnings = append(warnings, v2SkillWarnings(validated.Skills, source.Dir)...)
	if !hasIdentity {
		warnings = append(warnings, ImageDiagnostic{Path: "prompts", Message: "identity placeholder is omitted"})
	}
	for _, capability := range source.Capabilities {
		if capability.Name == "loop" && !hasFinish {
			warnings = append(warnings, ImageDiagnostic{Path: "prompts", Message: "loop capability has no visible finishing instruction layer"})
		}
		if !staticForCapability[capability.Name] {
			warnings = append(warnings, ImageDiagnostic{Path: "capabilities", Message: fmt.Sprintf("capability %s has no obvious static instruction layer", capability.Name)})
		}
	}
	return warnings
}

// markStaticCapabilities records the capabilities whose instructions a prompt file carries.
func markStaticCapabilities(staticForCapability map[string]bool, entrySource string, sourceCapabilities []imagefile.V2Capability) {
	for _, capability := range sourceCapabilities {
		needle := "/skills/" + capability.Name + "/"
		if strings.Contains(filepath.ToSlash(entrySource), needle) || strings.HasPrefix(entrySource, "$MODULES/"+capability.Name+"/") {
			staticForCapability[capability.Name] = true
		}
	}
}

// staticModuleVersionWarning compares the version in a $MODULES prompt path
// with the capability's active version.
func staticModuleVersionWarning(index int, entrySource string, moduleStore *modulehost.Store) (ImageDiagnostic, bool) {
	if moduleStore == nil || !strings.HasPrefix(entrySource, "$MODULES/") {
		return ImageDiagnostic{}, false
	}
	parts := strings.Split(strings.TrimPrefix(entrySource, "$MODULES/"), "/")
	if len(parts) < 3 {
		return ImageDiagnostic{}, false
	}
	active, ok, err := moduleStore.ActiveVersion(parts[0])
	if err != nil || !ok || active == parts[1] {
		return ImageDiagnostic{}, false
	}
	return ImageDiagnostic{Path: fmt.Sprintf("prompts[%d]", index), Message: fmt.Sprintf("static module version %s/%s differs from active runtime version %s", parts[0], parts[1], active)}, true
}

// v2SkillWarnings reports host-bound skill paths, then the skills a harness
// also sees in another scope.
func v2SkillWarnings(skills []agentskills.Metadata, sourceDir string) []ImageDiagnostic {
	warnings := []ImageDiagnostic{}
	skillIndex := make(map[string]int, len(skills))
	skillNames := make([]string, 0, len(skills))
	for i, skill := range skills {
		skillIndex[skill.Name] = i
		skillNames = append(skillNames, skill.Name)
		if filepath.IsAbs(skill.Source) {
			warnings = append(warnings, ImageDiagnostic{Path: fmt.Sprintf("skills[%d]", i), Message: "absolute skill path makes the original source host-bound"})
		}
	}
	if home, err := os.UserHomeDir(); err == nil {
		for _, duplicate := range agentskills.FindScopeDuplicates(skillNames, sourceDir, home) {
			warnings = append(warnings, ImageDiagnostic{
				Path:    fmt.Sprintf("skills[%d]", skillIndex[duplicate.Name]),
				Message: fmt.Sprintf("skill %s is also visible in %s scope; native harness precedence applies", duplicate.Name, duplicate.Scope),
			})
		}
	}
	return warnings
}

func imageTemplate() dispatch.Command {
	return registry.WithResult[ImagePromptTemplate](imageReadCommand(dispatch.Command{
		Path: "image.template", Summary: "Show an image prompt template",
		Args: []registry.Arg{{Name: "ref", Type: registry.String, Required: true, Help: "image ref name:tag"}},
		HTTP: &registry.HTTPRoute{Method: http.MethodGet, Path: "/api/images/{ref}/template"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			ref, err := parseImageRef(p.Params)
			if err != nil {
				return nil, err
			}
			template, err := imageStore(c).ReadTemplate(ref)
			if err != nil {
				return nil, api.UserError{Code: "not_found", Msg: err.Error()}
			}
			return imagePromptTemplate(template), nil
		},
	}))
}

func sharedImageSource(c *dispatch.Ctx, m image.Manifest) (imageprovenance.Record, bool) {
	source := imagekit.BuildSource(imageStore(c).Dir, m.Name, m.Digest)
	if source == "" {
		return imageprovenance.Record{}, false
	}
	info, err := os.Stat(source)
	return imageprovenance.Record{Ref: m.Name + ":" + m.Tag, Digest: m.Digest, SourceCWD: source, BuiltAt: m.BuiltAt, SourceAvailable: err == nil && info.IsDir()}, true
}

func imageProvenance() dispatch.Command {
	return registry.WithResult[ImageProvenance](imageReadCommand(dispatch.Command{
		Path: "image.provenance", Summary: "Show local image source provenance",
		Args: []registry.Arg{{Name: "ref", Type: registry.String, Required: true, Help: "image ref name:tag"}},
		HTTP: &registry.HTTPRoute{Method: http.MethodGet, Path: "/api/images/{ref}/provenance"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			ref, err := parseImageRef(p.Params)
			if err != nil {
				return nil, err
			}
			absent := ImageProvenance{Ref: ref.String()}
			if c.Store == nil {
				return absent, nil
			}
			record, ok, err := (imageprovenance.Store{DB: c.Store.DB}).Get(ref.String())
			if err != nil {
				return nil, err
			}
			current, err := imageStore(c).Inspect(ref)
			if err != nil {
				if !ok {
					return absent, nil
				}
				return nil, err
			}
			if !ok || record.Digest != current.Digest {
				record, ok = sharedImageSource(c, current)
				if !ok {
					return absent, nil
				}
			}
			result := ImageProvenance{
				Ref: record.Ref, Digest: &record.Digest, SourceCWD: ImageNullableString{Value: record.SourceCWD, Valid: true},
				BuiltAt: &record.BuiltAt, SourceAvailable: record.SourceAvailable,
			}
			if snapshot, found, lookupErr := imageSnapshotStore(c).Lookup(context.Background(), ref.String()); lookupErr != nil {
				return nil, lookupErr
			} else if found && snapshot.ImageDigest == record.Digest {
				result.SourceName, result.SourceDigest = &snapshot.SourceName, &snapshot.SourceDigest
				result.RepositoryID, result.GitCommit, result.LockDigest = &snapshot.RepositoryID, &snapshot.GitCommit, &snapshot.LockDigest
			}
			return result, nil
		},
	}))
}

func imageLs() dispatch.Command {
	return registry.WithResult[ImageListResult](dispatch.Command{
		Path:    "image.ls",
		Summary: "List built agent images",
		HTTP:    &registry.HTTPRoute{Method: "GET", Path: "/api/images"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			mans, err := imageStore(c).List()
			if err != nil {
				return nil, err
			}
			currentAgents := map[string][]string{}
			pendingAgents := map[string][]string{}
			if c.Store != nil {
				rows, queryErr := c.Store.Reader().Query(`SELECT name, image_ref, pending_image_ref FROM agents ORDER BY name`)
				if queryErr != nil {
					return nil, queryErr
				}
				for rows.Next() {
					var name, currentRef, pendingRef string
					if scanErr := rows.Scan(&name, &currentRef, &pendingRef); scanErr != nil {
						tidy.Close(nil, rows)
						return nil, scanErr
					}
					currentAgents[currentRef] = append(currentAgents[currentRef], name)
					if pendingRef != "" {
						pendingAgents[pendingRef] = append(pendingAgents[pendingRef], name)
					}
				}
				if rowsErr := rows.Err(); rowsErr != nil {
					tidy.Close(nil, rows)
					return nil, rowsErr
				}
				if closeErr := rows.Close(); closeErr != nil {
					return nil, closeErr
				}
			}
			sourceByDigest := map[string]string{}
			sources, err := imageSourceStore(c).List()
			if err != nil {
				if c.Log != nil {
					c.Log.Warn("image source metadata unavailable while listing images", "err", err)
				}
			} else {
				for _, source := range sources {
					if source.LastBuild != nil {
						sourceByDigest[source.LastBuild.Digest] = source.Name
					}
				}
			}
			images := make([]ImageSummary, 0, len(mans))
			for _, m := range mans {
				ref := m.Name + ":" + m.Tag
				item := ImageSummary{
					SchemaVersion: m.SchemaVersion,
					Name:          m.Name,
					Tag:           m.Tag,
					Digest:        m.Digest,
					BuiltAt:       m.BuiltAt,
					Bare:          m.Bare,
					CurrentAgents: currentAgents[ref],
					PendingAgents: pendingAgents[ref],
					ImageVersion:  m.ImageVersion,
					Source:        sourceByDigest[m.Digest],
				}
				if c.Store != nil {
					provenance, ok, lookupErr := (imageprovenance.Store{DB: c.Store.DB}).Get(ref)
					if !ok || provenance.Digest != m.Digest {
						provenance, ok = sharedImageSource(c, m)
					}
					if lookupErr == nil && ok {
						item.SourceCWD = &provenance.SourceCWD
						item.SourceAvailable = &provenance.SourceAvailable
					}
				}
				item.Exportable = !image.IsReserved(image.Ref{Name: m.Name, Tag: m.Tag})
				if snapshot, ok, lookupErr := imageSnapshotStore(c).Lookup(context.Background(), ref); lookupErr != nil {
					if c.Log != nil {
						c.Log.Warn("image source snapshot unavailable while listing images", "err", lookupErr)
					}
					// Legacy snapshot metadata remains readable but no longer controls artifact export.
				} else if ok && snapshot.ImageDigest == m.Digest {
					item.SourceDigest = &snapshot.SourceDigest
				}
				images = append(images, item)
			}
			return ImageListResult{Images: images, Count: len(images)}, nil
		},
	})
}

func imageInspect() dispatch.Command {
	return registry.WithResult[ImageManifest](imageReadCommand(dispatch.Command{
		Path:    "image.inspect",
		Summary: "Show an image manifest",
		Args:    []registry.Arg{{Name: "ref", Type: registry.String, Required: true, Help: "image ref name:tag"}},
		HTTP:    &registry.HTTPRoute{Method: "GET", Path: "/api/images/{ref}"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			ref, err := parseImageRef(p.Params)
			if err != nil {
				return nil, err
			}
			man, err := imageStore(c).Inspect(ref)
			if err != nil {
				return nil, api.UserError{Code: "not_found", Msg: err.Error()}
			}
			return imageManifest(man), nil
		},
	}))
}

func imagePrompt() dispatch.Command {
	return registry.WithResult[ImagePromptResult](imageReadCommand(dispatch.Command{
		Path:    "image.prompt",
		Summary: "Print an image's assembled prompt",
		Args:    []registry.Arg{{Name: "ref", Type: registry.String, Required: true, Help: "image ref name:tag"}},
		HTTP:    &registry.HTTPRoute{Method: "GET", Path: "/api/images/{ref}/prompt"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			ref, err := parseImageRef(p.Params)
			if err != nil {
				return nil, err
			}
			s, err := imageStore(c).RenderPrompt(ref)
			if err != nil {
				return nil, api.UserError{Code: "not_found", Msg: err.Error()}
			}
			return ImagePromptResult{Prompt: s}, nil
		},
	}))
}

func imageFiles() dispatch.Command {
	return registry.WithResult[ImageFilesResult](imageReadCommand(dispatch.Command{
		Path:    "image.files",
		Summary: "List the files packed into an image",
		Args:    []registry.Arg{{Name: "ref", Type: registry.String, Required: true, Help: "image ref name:tag"}},
		HTTP:    &registry.HTTPRoute{Method: "GET", Path: "/api/images/{ref}/files"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			ref, err := parseImageRef(p.Params)
			if err != nil {
				return nil, err
			}
			entries, err := imageStore(c).ListFiles(ref)
			if err != nil {
				return nil, api.UserError{Code: "not_found", Msg: err.Error()}
			}
			return ImageFilesResult{Files: convertSlice(entries, func(e image.FileEntry) ImageFileEntry { return ImageFileEntry(e) }), Count: len(entries)}, nil
		},
	}))
}

func imageFileRead() dispatch.Command {
	return registry.WithResult[ImageFileContent](imageReadCommand(dispatch.Command{
		Path:    "image.file",
		Summary: "Read a single file packed into an image",
		Args: []registry.Arg{
			{Name: "ref", Type: registry.String, Required: true, Help: "image ref name:tag"},
			{Name: "path", Type: registry.String, Required: true, Help: "in-image file path"},
		},
		HTTP: &registry.HTTPRoute{Method: "GET", Path: "/api/images/{ref}/files/{path...}"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			ref, err := parseImageRef(p.Params)
			if err != nil {
				return nil, err
			}
			name := p.String("path")
			data, err := imageStore(c).ReadFile(ref, name)
			if err != nil {
				return nil, api.UserError{Code: "not_found", Msg: err.Error()}
			}
			return ImageFileContent{Path: name, Content: string(data)}, nil
		},
	}))
}

func imageRm() dispatch.Command {
	return registry.WithResult[ImageRemoveResult](dispatch.Command{
		Path:    "image.rm",
		Summary: "Remove a built image",
		Args:    []registry.Arg{{Name: "ref", Type: registry.String, Required: true, Help: "image ref name:tag"}},
		HTTP:    &registry.HTTPRoute{Method: "DELETE", Path: "/api/images/{ref}"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			var result any
			// The store lock, not the name lock: removal checks that no
			// agent has the ref active or pending, and assignment changes
			// those under the store lock.
			err := imageStore(c).WithStoreLock(func() error {
				ref, err := parseImageRef(p.Params)
				if err != nil {
					return err
				}
				if image.IsReserved(ref) {
					return api.UserError{Code: "reserved_image", Msg: "image " + ref.String() + " is managed by tariboyd"}
				}
				if c.Store != nil {
					var users int
					if err := c.Store.DB.QueryRow(`SELECT COUNT(*) FROM agents WHERE image_ref=? OR pending_image_ref=?`, ref.String(), ref.String()).Scan(&users); err != nil {
						return err
					}
					if users > 0 {
						return api.UserError{Code: "image_in_use", Msg: "image " + ref.String() + " is active or pending for an agent", Status: http.StatusConflict}
					}
				}
				if c.Store != nil {
					if err := (imageprovenance.Store{DB: c.Store.DB}).Delete(ref.String()); err != nil {
						return err
					}
				}
				if err := imageStore(c).Remove(ref); err != nil {
					return api.UserError{Code: "not_found", Msg: err.Error()}
				}
				result = ImageRemoveResult{Removed: ref.String()}
				return nil
			})
			return result, err
		},
	})
}

func parseImageRef(p registry.Params) (image.Ref, error) {
	raw := p.String("ref")
	ref, err := image.ParseRef(raw)
	if err != nil {
		return image.Ref{}, api.UserError{Code: "bad_ref", Msg: err.Error()}
	}
	return ref, nil
}

// imageReadCommand keeps each detail read in one published generation. Clients
// pass the displayed manifest digest to reject a ref rebuilt between requests.
func imageReadCommand(command dispatch.Command) dispatch.Command {
	command.Args = append(command.Args, registry.Arg{Name: "expected_digest", Flag: "expected-digest", Type: registry.String, Help: "reject a changed image digest"})
	handler := command.Handler
	command.Handler = func(c *dispatch.Ctx, p registry.Request) (any, error) {
		var result any
		// A detail read touches one image name. An unparsable ref locks its
		// raw text and the handler then rejects it.
		name := p.String("ref")
		if ref, err := image.ParseRef(name); err == nil {
			name = ref.Name
		}
		err := imageStore(c).WithRefLock(name, func() error {
			if expected := p.String("expected_digest"); expected != "" {
				ref, err := parseImageRef(p.Params)
				if err != nil {
					return err
				}
				manifest, err := imageStore(c).Inspect(ref)
				if err != nil {
					return api.UserError{Code: "not_found", Msg: err.Error()}
				}
				if manifest.Digest != expected {
					return api.UserError{Code: "image_changed", Msg: "Image changed; refresh to inspect the new build", Status: http.StatusConflict}
				}
			}
			var err error
			result, err = handler(c, p)
			return err
		})
		return result, err
	}
	return command
}
