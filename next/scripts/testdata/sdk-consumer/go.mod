module example.com/sdk-consumer

go 1.26.3

replace github.com/alekzonder/tariboy/next => ../../..

require (
	github.com/alekzonder/tariboy/next v0.0.0
	github.com/alekzonder/tariboy/next/libs/rpckit v0.0.0
	github.com/alekzonder/tariboy/next/modules/tasks v0.0.0
)

require (
	github.com/bahlo/generic-list-go v0.2.0 // indirect
	github.com/buger/jsonparser v1.1.2 // indirect
	github.com/coder/websocket v1.8.15 // indirect
	github.com/invopop/jsonschema v0.14.0 // indirect
	github.com/pb33f/ordered-map/v2 v2.3.1 // indirect
	go.yaml.in/yaml/v4 v4.0.0-rc.2 // indirect
)

replace github.com/alekzonder/tariboy/next/libs/rpckit => ../../../libs/rpckit

replace github.com/alekzonder/tariboy/next/modules/tasks => ../../../modules/tasks
