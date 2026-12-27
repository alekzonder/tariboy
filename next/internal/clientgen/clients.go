package clientgen

import (
	"fmt"
	"go/format"
	"go/token"
	"slices"
	"strings"
)

type tree struct {
	children map[string]*tree
	leaves   []operation
}

func (g *generator) tree() *tree {
	root := &tree{}
	for _, op := range g.ops {
		if op.notify {
			continue
		}
		t := root
		for _, part := range op.parts[:len(op.parts)-1] {
			if t.children == nil {
				t.children = map[string]*tree{}
			}
			name := title(part)
			if t.children[name] == nil {
				t.children[name] = &tree{}
			}
			t = t.children[name]
		}
		t.leaves = append(t.leaves, op)
	}
	return root
}

func (op operation) leaf() string { return title(op.parts[len(op.parts)-1]) }

func (g *generator) golang() ([]byte, error) {
	var b strings.Builder
	pkg := strings.ReplaceAll(g.owner, "-", "_")
	if g.peer {
		pkg = "peer"
	}
	if token.Lookup(pkg).IsKeyword() || pkg == "main" {
		pkg += "client"
	}
	fmt.Fprintf(&b, "%spackage %s\nimport(\n", Banner, pkg)
	types := g.types.String()
	if slices.ContainsFunc(g.ops, func(op operation) bool { return op.multipart }) {
		b.WriteString("\"io\"\n")
	}
	preview := slices.ContainsFunc(g.ops, func(op operation) bool {
		return op.name == "daemon.operation.preview" && stringAt(op.output, "$ref") == "#/components/schemas/daemon.operation.approval"
	})
	if preview {
		b.WriteString("\"bytes\"\n\"errors\"\n")
	}
	if preview || strings.Contains(types, "json.RawMessage") {
		b.WriteString("\"encoding/json\"\n")
	}
	b.WriteString("\"context\"\n")
	if !g.peer {
		b.WriteString("\"github.com/alekzonder/tariboy/next/libs/rpckit/sdk\"\n")
	}
	caller := "*sdk.Connection"
	if g.owner != "http" {
		b.WriteString("\"github.com/alekzonder/tariboy/next/libs/rpckit\"\n")
		if g.peer {
			caller = "*rpckit.Peer"
		} else if g.owner != "core" {
			caller = "sdk.Caller"
		}
	}
	fmt.Fprintf(&b, ")\nconst Version=%q\n%s\n", g.version, types)
	if preview {
		b.WriteString(`
// Installation approval must include the complete set of requested permissions.
func (v *DaemonOperationPreviewResult) UnmarshalJSON(data []byte) error {
 type result DaemonOperationPreviewResult
 var wire struct{
 result
 Permissions *SchemaDaemonOperationPermissions ` + "`" + `json:"permissions"` + "`" + `
 }
 decoder:=json.NewDecoder(bytes.NewReader(data))
 decoder.DisallowUnknownFields()
 if err:=decoder.Decode(&wire);err!=nil{return err}
 if wire.Permissions==nil{return errors.New("missing module permissions")}
 *v=DaemonOperationPreviewResult(wire.result)
 v.Permissions=*wire.Permissions
 return nil
}
`)
	}
	var init strings.Builder
	fmt.Fprintf(&init, "func NewClient(c %s)*Client{var v Client\n", caller)
	g.tree().goNode(&b, &init, "", "v", caller)
	b.WriteString(init.String() + "return &v}\n")
	return format.Source([]byte(b.String()))
}

func (op operation) goVersion(b *strings.Builder) string {
	if op.since != "" {
		return literal(op.since)
	}
	if len(op.fieldVersions) == 0 {
		return "Version"
	}
	b.WriteString("version:=Version\n")
	for _, gate := range op.fieldVersions {
		var cond []string
		for _, f := range gate.fields {
			cond = append(cond, "p."+title(f)+"!=nil")
		}
		fmt.Fprintf(b, "if %s { version=%q }\n", strings.Join(cond, " || "), gate.since)
	}
	return "version"
}

func (t *tree) goNode(b, init *strings.Builder, prefix, path, caller string) {
	receiver := prefix + "Client"
	fmt.Fprintf(b, "type %s struct{\n", receiver)
	if len(t.leaves) > 0 {
		fmt.Fprintf(b, "c %s\n", caller)
		fmt.Fprintf(init, "%s.c=c\n", path)
	}
	for _, part := range keys(t.children) {
		fmt.Fprintf(b, "%s %sClient\n", part, prefix+part)
	}
	b.WriteString("}\n")
	for _, op := range t.leaves {
		extra := ""
		if op.multipart {
			extra = ", files []io.Reader"
		}
		fmt.Fprintf(b, "func(v %s)%s(ctx context.Context,p %sParams%s)(%sResult,error){\nvar out %sResult\n", receiver, op.leaf(), op.base(), extra, op.base(), op.base())
		switch {
		case op.multipart:
			b.WriteString("err:=v.c.UploadThreadAttachments(ctx,p,files,&out)\n")
		case op.document:
			path := strings.Replace(literal(op.path), "{name}", `"+p.Name+"`, 1)
			fmt.Fprintf(b, "err:=v.c.Document(ctx,%s,&out)\n", path)
		case op.action != "":
			fmt.Fprintf(b, "body:=struct{Action string `json:\"action\"`; %sParams}{%q,p}\nerr:=v.c.HTTP(ctx,%q,body,&out)\n", op.base(), op.action, op.path)
		case op.path != "":
			fmt.Fprintf(b, "err:=v.c.HTTP(ctx,%q,p,&out)\n", op.path)
		default:
			if op.ws && caller != "*rpckit.Peer" {
				b.WriteString("ctx=sdk.WithWebSocket(ctx)\n")
			}
			version := op.goVersion(b)
			fmt.Fprintf(b, "err:=v.c.Call(rpckit.WithAPIVersion(ctx,%s),%q,p,&out)\n", version, op.name)
		}
		b.WriteString("return out,err}\n")
		if op.event != nil && caller != "*rpckit.Peer" {
			fmt.Fprintf(b, "func(v %s)Stream%s(ctx context.Context,p %sParams,pos rpckit.Cursor,onBatch func(rpckit.Batch[%sEvent]),onEnd func(sdk.StreamEnd))(func()error,error){return sdk.Stream(rpckit.WithAPIVersion(ctx,Version),v.c,%q,p,pos,onBatch,onEnd)}\n", receiver, op.leaf(), op.base(), op.base(), op.name)
		}
		if op.name == "core.thread.watch" && op.event != nil && caller != "*rpckit.Peer" {
			b.WriteString(`func(v CoreThreadClient)WatchEvents(ctx context.Context,p CoreThreadWatchParams,onData func(CoreThreadEventsParams),onError func(error))(func()error,error){
 if onData==nil||onError==nil{return nil,sdk.ErrStreamCallbacks}
 ctx=sdk.WithStreamDisconnect(ctx,onError)
 var pos rpckit.Cursor
 if p.RunId!=nil {pos.Generation=*p.RunId}
 if p.After!=nil {pos.After=*p.After}
 return sdk.Stream(rpckit.WithAPIVersion(ctx,Version),v.c,"core.thread.watch",CoreThreadWatchParams{Id:p.Id},pos,func(b rpckit.Batch[SchemaCoreThreadEvent]){
 if b.Gap{onError(sdk.ErrGap)}
 onData(CoreThreadEventsParams{Id:p.Id,RunId:b.Generation,Seq:b.Seq,Gap:b.Gap,Events:b.Events})
 },func(end sdk.StreamEnd){if end.Error!=nil{onError(end.Error)}})
}
`)
		} else if (op.watch || op.name == "core.thread.watch") && caller != "*rpckit.Peer" {
			method, result := "Watch"+op.leaf(), op.base()+"Result"
			if op.name == "core.thread.watch" {
				method, result = "WatchEvents", "CoreThreadEventsParams"
			}
			fmt.Fprintf(b, "func(v %s)%s(ctx context.Context,p %sParams,onData func(%s),onError func(error))(func()error,error){", receiver, method, op.base(), result)
			version := op.goVersion(b)
			fmt.Fprintf(b, "return sdk.Watch(rpckit.WithAPIVersion(ctx,%s),v.c,%q,p,onData,onError)}\n", version, op.name)
		}
	}
	for _, part := range keys(t.children) {
		t.children[part].goNode(b, init, prefix+part, path+"."+part, caller)
	}
}

func (g *generator) typescript() []byte {
	var b strings.Builder
	caller := "RpcClient"
	if g.owner == "http" {
		caller = "Connection"
	}
	b.WriteString(Banner + "import { type " + caller + ", type CallOptions, codec } from '@tariboy/client'\n\n")
	fmt.Fprintf(&b, "export const version = %q\n%s\nconst components = %s\n\nexport function create%sClient(c: %s) {\n  return {\n", g.version, g.types.String(), g.codecs(), title(g.owner), caller)
	var thread any
	for _, op := range g.ops {
		if op.name == "core.thread.events" {
			thread = op.input
		}
	}
	g.tree().tsNode(&b, "    ", thread)
	b.WriteString("  }\n}\n")
	return []byte(b.String())
}

func (t *tree) tsNode(b *strings.Builder, indent string, thread any) {
	for _, key := range keys(t.children) {
		fmt.Fprintf(b, "%s%s: {\n", indent, lower(key))
		t.children[key].tsNode(b, indent+"  ", thread)
		fmt.Fprintf(b, "%s},\n", indent)
	}
	for _, op := range t.leaves {
		name, base := lower(op.leaf()), op.base()
		fmt.Fprintf(b, "%s%s: ", indent, name)
		if op.document {
			path := strings.Replace(literal(op.path), "{name}", `"+encodeURIComponent(p.name)+"`, 1)
			fmt.Fprintf(b, "%s => c.http<%sResult>(%s, undefined),\n", "(p: "+base+"Params)", base, path)
			continue
		}
		if op.multipart {
			fmt.Fprintf(b, "(p: %sParams, files: File[], signal?: AbortSignal) => c.uploadThreadAttachments<%sResult>(p, files, signal),\n", base, base)
			continue
		}
		if op.path != "" {
			param := "p"
			if op.action != "" {
				param = fmt.Sprintf("{ ...p, action: %q }", op.action)
			}
			fmt.Fprintf(b, "(p: %sParams) => c.http<%sResult>(%q, %s),\n", base, base, op.path, param)
			continue
		}
		options := "options"
		if op.ws {
			options = "{ ...options, transport: 'ws' }"
		}
		params := "p"
		if shape := numeric(op.input); shape != nil {
			params = "codec<" + base + "Params>(" + literal(shape) + ", components)(structuredClone(p))"
		}
		version := "version"
		if op.since != "" {
			version = literal(op.since)
		}
		for _, gate := range op.fieldVersions {
			var cond []string
			for _, f := range gate.fields {
				cond = append(cond, "p."+f+" === undefined")
			}
			version = strings.Join(cond, " && ") + " ? " + version + " : " + literal(gate.since)
		}
		call := fmt.Sprintf("async (p: %sParams, options?: CallOptions) => c.call<%sResult>(%q, %s, %s, %s%s)", base, base, op.name, params, version, options, decoder(base+"Result", op.output))
		if op.watch || op.event != nil {
			fmt.Fprintf(b, "Object.assign(%s, {\n", call)
			if op.watch {
				fmt.Fprintf(b, "%s  watch: async (p: %sParams, onData: (data: %sResult) => void, onError: (e: Error) => void) => c.watch(%q, %s, onData, onError, %s%s),\n", indent, base, base, op.name, params, version, decoder(base+"Result", op.output))
			}
			if op.event != nil {
				fmt.Fprintf(b, "%s  stream: async (p: %sParams, cursor: import('@tariboy/client').StreamCursor, onBatch: (batch: import('@tariboy/client').StreamBatch<%sEvent>) => void, onEnd: (end: import('@tariboy/client').StreamEnd) => void) => c.stream<%sEvent>(%q, %s, cursor, onBatch, onEnd, version%s),\n", indent, base, base, base, op.name, params, decoder(base+"Event", op.event))
			}
			fmt.Fprintf(b, "%s}),\n", indent)
		} else {
			fmt.Fprintf(b, "%s,\n", call)
		}

		if op.name == "core.thread.watch" {
			fmt.Fprintf(b, "%swatchEvents: async (p: CoreThreadWatchParams, onData: (data: CoreThreadEventsParams) => void, onError: (e: Error) => void) => c.watchThread(%s, onData, onError, version%s),\n", indent, params, decoder("CoreThreadEventsParams", thread))
		}
	}
}
func decoder(name string, schema any) string {
	if shape := numeric(schema); shape != nil {
		return ", codec<" + name + ">(" + literal(shape) + ", components)"
	}
	return ""
}
