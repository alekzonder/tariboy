package cli

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/alekzonder/tariboy/internal/apierror"
	"github.com/alekzonder/tariboy/internal/core/client"
	"github.com/alekzonder/tariboy/internal/core/registry"
	"github.com/alekzonder/tariboy/internal/operatorproto"
)

func copyFile(c *Ctx, p registry.Request) (any, error) {
	name, remote, local, upload, err := parseCp(p.String("src"), p.String("dst"))
	if err != nil {
		return nil, apierror.UserError{Code: "bad_args", Msg: err.Error()}
	}
	cl := client.New(c.Socket)
	if upload {
		file, err := os.Open(local)
		if err != nil {
			return nil, apierror.UserError{Code: "read_failed", Msg: err.Error()}
		}
		defer file.Close()
		info, err := file.Stat()
		if err != nil {
			return nil, apierror.UserError{Code: "read_failed", Msg: err.Error()}
		}
		if info.Size() > operatorproto.MaxFileUploadBytes {
			return nil, apierror.UserError{Code: "too_large", Msg: "file exceeds 1 GiB"}
		}
		return cl.UploadFile("/api/files/raw?name="+url.QueryEscape(filepath.Base(local)), file, info.Size())
	}
	raw, err := cl.Call("GET", "/api/agents/"+name+"/files", map[string]string{"name": name, "path": remote})
	if err != nil {
		return nil, err
	}
	var res struct {
		Content string `json:"content"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, err
	}
	data, err := base64.StdEncoding.DecodeString(res.Content)
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(local, data, 0o600); err != nil {
		return nil, err
	}
	return FileCopyResult{Copied: fmt.Sprintf("%s:%s -> %s", name, remote, local)}, nil
}

// FileCopyResult names the agent file cp downloaded and where it wrote it.
type FileCopyResult struct {
	Copied string `json:"copied"`
}

// parseCp accepts a local upload or an agent-relative download with a local destination.
func parseCp(src, dst string) (name, remote, local string, upload bool, err error) {
	sn, sp, sIsRemote := splitAgentPath(src)
	_, _, dIsRemote := splitAgentPath(dst)
	switch {
	case sIsRemote && sp != "" && dst != "" && !dIsRemote:
		return sn, sp, dst, false, nil // download AGENT:SRC -> DST
	case !sIsRemote && src != "" && dst == "":
		return "", "", src, true, nil // upload LOCAL_FILE -> shared server directory
	default:
		return "", "", "", false, fmt.Errorf("use cp LOCAL_FILE to upload to the server, or cp AGENT:SRC LOCAL_DST to download; agent upload destinations are not supported")
	}
}

func splitAgentPath(s string) (name, path string, isRemote bool) {
	i := strings.Index(s, ":")
	// A leading "./" or absolute path has no early colon; a Windows drive is out of scope.
	if i <= 0 || strings.Contains(s[:i], "/") {
		return "", s, false
	}
	return s[:i], s[i+1:], true
}
