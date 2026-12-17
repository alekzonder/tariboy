module github.com/alekzonder/tariboy/examples/modules/echo

go 1.26.3

require (
	github.com/alekzonder/tariboy/libs/moduleproto v0.0.0-20261217043815-af838b0d9fa5
	github.com/alekzonder/tariboy/libs/rpckit v0.0.0-20261217041326-f82acdaafeed
)

require (
	github.com/bahlo/generic-list-go v0.2.0 // indirect
	github.com/buger/jsonparser v1.1.2 // indirect
	github.com/coder/websocket v1.8.15 // indirect
	github.com/invopop/jsonschema v0.14.0 // indirect
	github.com/pb33f/ordered-map/v2 v2.3.1 // indirect
	go.yaml.in/yaml/v4 v4.0.0-rc.2 // indirect
)

replace github.com/alekzonder/tariboy/libs/moduleproto => ../../../libs/moduleproto

replace github.com/alekzonder/tariboy/libs/rpckit => ../../../libs/rpckit
