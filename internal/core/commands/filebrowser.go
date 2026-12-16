package commands

import (
	"errors"

	"github.com/alekzonder/tariboy/internal/core/api"
	"github.com/alekzonder/tariboy/internal/core/dispatch"
	"github.com/alekzonder/tariboy/internal/core/filebrowser"
	"github.com/alekzonder/tariboy/internal/core/registry"
)

// fbErr maps a *filebrowser.Error to the api JSON error envelope (400 with its
// stable code); any other error falls through to the generic 500 path.
func fbErr(err error) error {
	var fe *filebrowser.Error
	if errors.As(err, &fe) {
		return api.UserError{Code: fe.Code, Msg: fe.Msg}
	}
	return err
}

// The file-browser routes live under the singular /file namespace. Listing is
// /file/list rather than /files because GET /api/agents/{name}/files is
// already owned by the cp download command (agentPull).

func fileList() dispatch.Command {
	return registry.WithResult[AgentFileList](dispatch.Command{
		Path:    "agent.file.list",
		Summary: "List a directory in an agent's cwd (jailed)",
		Args: []registry.Arg{
			{Name: "name", Type: registry.String, Required: true, Help: "agent name"},
			{Name: "path", Type: registry.String, Help: "directory relative to cwd (empty => root)"},
		},
		HTTP: &registry.HTTPRoute{Method: "GET", Path: "/api/agents/{name}/file/list"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			root, err := agentCwdFor(c, p.String("name"))
			if err != nil {
				return nil, err
			}
			entries, err := filebrowser.List(root, p.String("path"))
			if err != nil {
				return nil, fbErr(err)
			}
			return newAgentFileList(p.String("path"), entries), nil
		},
	})
}

func fileRead() dispatch.Command {
	return registry.WithResult[AgentFileContent](dispatch.Command{
		Path:    "agent.file.read",
		Summary: "Read a file from an agent's cwd (text; binary/large => marker)",
		Args: []registry.Arg{
			{Name: "name", Type: registry.String, Required: true, Help: "agent name"},
			{Name: "path", Type: registry.String, Required: true, Help: "file relative to cwd"},
		},
		HTTP: &registry.HTTPRoute{Method: "GET", Path: "/api/agents/{name}/file"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			root, err := agentCwdFor(c, p.String("name"))
			if err != nil {
				return nil, err
			}
			content, err := filebrowser.Read(root, p.String("path"))
			if err != nil {
				return nil, fbErr(err)
			}
			return AgentFileContent{Path: content.Path, Kind: AgentFileKind(content.Kind), Data: content.Data, Size: content.Size}, nil
		},
	})
}

func fileWrite() dispatch.Command {
	return withMaxBody(registry.WithResult[AgentFileSaved](dispatch.Command{
		Path:    "agent.file.write",
		Summary: "Overwrite/save a file in an agent's cwd (jailed)",
		Args: []registry.Arg{
			{Name: "name", Type: registry.String, Required: true, Help: "agent name"},
			{Name: "path", Type: registry.String, Required: true, Help: "file relative to cwd"},
			{Name: "content", Type: registry.String, Required: true, Help: "new file content (text)"},
		},
		HTTP: &registry.HTTPRoute{Method: "PUT", Path: "/api/agents/{name}/file"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			root, err := agentCwdFor(c, p.String("name"))
			if err != nil {
				return nil, err
			}
			if err := filebrowser.Write(root, p.String("path"), []byte(p.String("content"))); err != nil {
				return nil, fbErr(err)
			}
			return AgentFileSaved{Path: p.String("path"), Saved: true}, nil
		},
	}), jsonEscapedBodyLimit(filebrowser.MaxReadBytes))
}

func fileCreate() dispatch.Command {
	return registry.WithResult[AgentFileCreated](dispatch.Command{
		Path:    "agent.file.create",
		Summary: "Create a file or folder in an agent's cwd (jailed)",
		Args: []registry.Arg{
			{Name: "name", Type: registry.String, Required: true, Help: "agent name"},
			{Name: "path", Type: registry.String, Required: true, Help: "path relative to cwd"},
			{Name: "type", Type: registry.String, Help: "file (default) or dir"},
		},
		HTTP: &registry.HTTPRoute{Method: "POST", Path: "/api/agents/{name}/file"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			root, err := agentCwdFor(c, p.String("name"))
			if err != nil {
				return nil, err
			}
			if err := filebrowser.Create(root, p.String("path"), p.String("type")); err != nil {
				return nil, fbErr(err)
			}
			return AgentFileCreated{Path: p.String("path"), Created: true}, nil
		},
	})
}

func fileRename() dispatch.Command {
	return registry.WithResult[AgentFileRenamed](dispatch.Command{
		Path:    "agent.file.rename",
		Summary: "Rename/move a file within an agent's cwd (jailed)",
		Args: []registry.Arg{
			{Name: "name", Type: registry.String, Required: true, Help: "agent name"},
			{Name: "from", Type: registry.String, Required: true, Help: "source path relative to cwd"},
			{Name: "to", Type: registry.String, Required: true, Help: "destination path relative to cwd"},
		},
		HTTP: &registry.HTTPRoute{Method: "POST", Path: "/api/agents/{name}/file/rename"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			root, err := agentCwdFor(c, p.String("name"))
			if err != nil {
				return nil, err
			}
			if err := filebrowser.Rename(root, p.String("from"), p.String("to")); err != nil {
				return nil, fbErr(err)
			}
			return AgentFileRenamed{From: p.String("from"), To: p.String("to"), Renamed: true}, nil
		},
	})
}

func fileDelete() dispatch.Command {
	return registry.WithResult[AgentFileDeleted](dispatch.Command{
		Path:    "agent.file.delete",
		Summary: "Delete a file or folder in an agent's cwd (jailed)",
		Args: []registry.Arg{
			{Name: "name", Type: registry.String, Required: true, Help: "agent name"},
			{Name: "path", Type: registry.String, Required: true, Help: "path relative to cwd"},
		},
		HTTP: &registry.HTTPRoute{Method: "DELETE", Path: "/api/agents/{name}/file"},
		Handler: func(c *dispatch.Ctx, p registry.Request) (any, error) {
			root, err := agentCwdFor(c, p.String("name"))
			if err != nil {
				return nil, err
			}
			if err := filebrowser.Delete(root, p.String("path")); err != nil {
				return nil, fbErr(err)
			}
			return AgentFileDeleted{Path: p.String("path"), Deleted: true}, nil
		},
	})
}
