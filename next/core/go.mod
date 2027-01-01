module github.com/alekzonder/tariboy/next/core

go 1.26.3

require (
	github.com/alekzonder/tariboy/next/libs/imagekit v0.0.0-20261228150432-2e19d0164118
	github.com/alekzonder/tariboy/next/libs/mailkit v0.0.0-20261223083140-955438a066ec
	github.com/alekzonder/tariboy/next/libs/moduleproto v0.0.0-20261230103655-cde15aa75b4d
	github.com/alekzonder/tariboy/next/libs/rpckit v0.0.0-20261229202525-2e0a0691c882
	github.com/google/go-containerregistry v0.22.1
	github.com/google/uuid v1.6.0
	go.opentelemetry.io/otel v1.48.0
	go.opentelemetry.io/otel/sdk v1.48.0
	go.opentelemetry.io/otel/trace v1.48.0
	golang.org/x/sys v0.50.0
	modernc.org/sqlite v1.53.0
)

require (
	github.com/cespare/xxhash/v2 v2.3.0 // indirect
	github.com/creack/pty v1.1.24 // indirect
	github.com/docker/cli v29.7.2+incompatible // indirect
	github.com/docker/docker-credential-helpers v0.9.3 // indirect
	github.com/go-logr/logr v1.4.4 // indirect
	github.com/go-logr/stdr v1.2.2 // indirect
	github.com/klauspost/compress v1.19.2 // indirect
	github.com/mfridman/interpolate v0.0.2 // indirect
	github.com/opencontainers/go-digest v1.0.0 // indirect
	github.com/opencontainers/image-spec v1.1.1 // indirect
	github.com/pelletier/go-toml/v2 v2.4.3 // indirect
	github.com/sethvargo/go-retry v0.3.0 // indirect
	github.com/sirupsen/logrus v1.9.4 // indirect
	github.com/tidwall/pretty v1.3.0 // indirect
	go.opentelemetry.io/auto/sdk v1.2.2 // indirect
	go.opentelemetry.io/otel/log v1.48.0 // indirect
	go.opentelemetry.io/otel/metric v1.48.0 // indirect
	go.uber.org/multierr v1.11.0 // indirect
	golang.org/x/mod v0.39.0 // indirect
	golang.org/x/sync v0.22.0 // indirect
)

require (
	github.com/alekzonder/tariboy/next/libs/commandkit v0.0.0-20261228152620-9e3bbabc4806 // indirect
	github.com/alekzonder/tariboy/next/libs/diagnostickit v0.0.0-20261217102703-7802524e0829
	github.com/alekzonder/tariboy/next/libs/harnesskit v0.0.0-20261230103655-cde15aa75b4d
	github.com/alekzonder/tariboy/next/libs/operationkit v0.0.0-20261217110441-0d89944f265d
	github.com/alekzonder/tariboy/next/libs/resourcekit v0.0.0-20261230103655-cde15aa75b4d
	github.com/alekzonder/tariboy/next/libs/skillkit v0.0.0-20261228133202-1a40e2d4b808
	github.com/bahlo/generic-list-go v0.2.0 // indirect
	github.com/buger/jsonparser v1.1.2 // indirect
	github.com/coder/websocket v1.8.15 // indirect
	github.com/doug-martin/goqu/v9 v9.19.0
	github.com/dustin/go-humanize v1.0.1 // indirect
	github.com/invopop/jsonschema v0.14.0 // indirect
	github.com/mattn/go-isatty v0.0.21 // indirect
	github.com/ncruces/go-strftime v1.0.0 // indirect
	github.com/pb33f/ordered-map/v2 v2.3.1 // indirect
	github.com/pressly/goose/v3 v3.27.1
	github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec // indirect
	go.yaml.in/yaml/v4 v4.0.0-rc.2 // indirect
	golang.org/x/text v0.37.0 // indirect
	gopkg.in/yaml.v3 v3.0.1 // indirect
	modernc.org/libc v1.73.4 // indirect
	modernc.org/mathutil v1.7.1 // indirect
	modernc.org/memory v1.11.0 // indirect
)

replace github.com/alekzonder/tariboy/next/libs/imagekit => ../libs/imagekit

replace github.com/alekzonder/tariboy/next/libs/mailkit => ../libs/mailkit

replace github.com/alekzonder/tariboy/next/libs/rpckit => ../libs/rpckit

replace github.com/alekzonder/tariboy/next/libs/moduleproto => ../libs/moduleproto

replace github.com/alekzonder/tariboy/next/libs/commandkit => ../libs/commandkit

replace github.com/alekzonder/tariboy/next/libs/diagnostickit => ../libs/diagnostickit

replace github.com/alekzonder/tariboy/next/libs/operationkit => ../libs/operationkit

replace github.com/alekzonder/tariboy/next/libs/harnesskit => ../libs/harnesskit

replace github.com/alekzonder/tariboy/next/libs/skillkit => ../libs/skillkit

replace github.com/alekzonder/tariboy/next/libs/resourcekit => ../libs/resourcekit
