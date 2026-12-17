module github.com/alekzonder/tariboy/next

go 1.26.3

replace github.com/alekzonder/tariboy/core => ../core

replace github.com/alekzonder/tariboy/libs/imagekit => ../libs/imagekit

replace github.com/alekzonder/tariboy/libs/mailkit => ../libs/mailkit

replace github.com/alekzonder/tariboy/libs/rpckit => ../libs/rpckit

require (
	github.com/alekzonder/tariboy/core v0.0.0
	github.com/alekzonder/tariboy/libs/mailkit v0.0.0
	github.com/alekzonder/tariboy/libs/rpckit v0.0.0
)

require (
	github.com/bahlo/generic-list-go v0.2.0 // indirect
	github.com/buger/jsonparser v1.1.2 // indirect
	github.com/coder/websocket v1.8.15 // indirect
	github.com/creack/pty v1.1.24 // indirect
	github.com/invopop/jsonschema v0.14.0 // indirect
	github.com/pb33f/ordered-map/v2 v2.3.1 // indirect
	go.yaml.in/yaml/v4 v4.0.0-rc.2 // indirect
	golang.org/x/sys v0.45.0 // indirect
)

replace github.com/alekzonder/tariboy/libs/moduleproto => ../libs/moduleproto
