module github.com/alekzonder/tariboy/next/core

go 1.26.3

require (
	github.com/alekzonder/tariboy/next/libs/imagekit v0.0.0-20261217151711-25227060bf34
	github.com/alekzonder/tariboy/next/libs/mailkit v0.0.0-20261217074837-e8effd3dd928
	github.com/alekzonder/tariboy/next/libs/moduleproto v0.0.0-20261217110441-0d89944f265d
	github.com/alekzonder/tariboy/next/libs/rpckit v0.0.0-20261217110441-0d89944f265d
	github.com/google/uuid v1.6.0
	golang.org/x/sys v0.47.0
	modernc.org/sqlite v1.53.0
)

require (
	github.com/creack/pty v1.1.24 // indirect
	github.com/docker/cli v29.7.2+incompatible // indirect
	github.com/docker/docker-credential-helpers v0.9.3 // indirect
	github.com/google/go-containerregistry v0.22.1 // indirect
	github.com/klauspost/compress v1.19.2 // indirect
	github.com/opencontainers/go-digest v1.0.0 // indirect
	github.com/opencontainers/image-spec v1.1.1 // indirect
	github.com/sirupsen/logrus v1.9.4 // indirect
	golang.org/x/sync v0.22.0 // indirect
)

require (
	github.com/alekzonder/tariboy/next/libs/commandkit v0.0.0-20261220053504-c4bc4739838a // indirect
	github.com/alekzonder/tariboy/next/libs/diagnostickit v0.0.0-20261217102703-7802524e0829
	github.com/alekzonder/tariboy/next/libs/harnesskit v0.0.0-20261218062736-71c5cae08a3a
	github.com/alekzonder/tariboy/next/libs/operationkit v0.0.0-20261217110441-0d89944f265d
	github.com/bahlo/generic-list-go v0.2.0 // indirect
	github.com/buger/jsonparser v1.1.2 // indirect
	github.com/coder/websocket v1.8.15 // indirect
	github.com/dustin/go-humanize v1.0.1 // indirect
	github.com/invopop/jsonschema v0.14.0 // indirect
	github.com/mattn/go-isatty v0.0.20 // indirect
	github.com/ncruces/go-strftime v1.0.0 // indirect
	github.com/pb33f/ordered-map/v2 v2.3.1 // indirect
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
