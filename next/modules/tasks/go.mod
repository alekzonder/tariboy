module github.com/alekzonder/tariboy/next/modules/tasks

go 1.26.3

require (
	github.com/alekzonder/tariboy/next/libs/commandkit v0.0.0-20261220053504-c4bc4739838a
	github.com/alekzonder/tariboy/next/libs/mailkit v0.0.0-20261223083140-955438a066ec
	github.com/alekzonder/tariboy/next/libs/moduleproto v0.0.0-20261229202525-2e0a0691c882
	github.com/alekzonder/tariboy/next/libs/rpckit v0.0.0-20261229202525-2e0a0691c882
	github.com/doug-martin/goqu/v9 v9.19.0
	github.com/google/uuid v1.6.0
	github.com/pressly/goose/v3 v3.27.1
	modernc.org/sqlite v1.53.0
)

require (
	github.com/bahlo/generic-list-go v0.2.0 // indirect
	github.com/buger/jsonparser v1.1.2 // indirect
	github.com/cespare/xxhash/v2 v2.3.0 // indirect
	github.com/coder/websocket v1.8.15 // indirect
	github.com/dustin/go-humanize v1.0.1 // indirect
	github.com/go-logr/logr v1.4.4 // indirect
	github.com/go-logr/stdr v1.2.2 // indirect
	github.com/invopop/jsonschema v0.14.0 // indirect
	github.com/mattn/go-isatty v0.0.21 // indirect
	github.com/mfridman/interpolate v0.0.2 // indirect
	github.com/ncruces/go-strftime v1.0.0 // indirect
	github.com/pb33f/ordered-map/v2 v2.3.1 // indirect
	github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec // indirect
	github.com/sethvargo/go-retry v0.3.0 // indirect
	go.opentelemetry.io/auto/sdk v1.2.2 // indirect
	go.opentelemetry.io/otel v1.48.0 // indirect
	go.opentelemetry.io/otel/log v1.48.0 // indirect
	go.opentelemetry.io/otel/metric v1.48.0 // indirect
	go.opentelemetry.io/otel/sdk v1.48.0 // indirect
	go.opentelemetry.io/otel/trace v1.48.0 // indirect
	go.uber.org/multierr v1.11.0 // indirect
	go.yaml.in/yaml/v4 v4.0.0-rc.2 // indirect
	golang.org/x/sync v0.20.0 // indirect
	golang.org/x/sys v0.50.0 // indirect
	modernc.org/libc v1.73.4 // indirect
	modernc.org/mathutil v1.7.1 // indirect
	modernc.org/memory v1.11.0 // indirect
)

replace github.com/alekzonder/tariboy/next/libs/moduleproto => ../../libs/moduleproto

replace github.com/alekzonder/tariboy/next/libs/rpckit => ../../libs/rpckit

replace github.com/alekzonder/tariboy/next/libs/commandkit => ../../libs/commandkit

replace github.com/alekzonder/tariboy/next/libs/mailkit => ../../libs/mailkit
