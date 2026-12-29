module github.com/alekzonder/tariboy/next/libs/resourcekit

go 1.26.3

require (
	github.com/alekzonder/tariboy/next/libs/imagekit v0.0.0-20261228133458-041f30d2f754
	github.com/google/uuid v1.6.0
)

require (
	github.com/creack/pty v1.1.24 // indirect
	github.com/docker/cli v29.7.2+incompatible // indirect
	github.com/docker/docker-credential-helpers v0.9.3 // indirect
	github.com/google/go-containerregistry v0.22.1 // indirect
	github.com/klauspost/compress v1.19.2 // indirect
	github.com/opencontainers/go-digest v1.0.0 // indirect
	github.com/opencontainers/image-spec v1.1.1 // indirect
	github.com/pelletier/go-toml/v2 v2.4.3 // indirect
	github.com/sirupsen/logrus v1.9.4 // indirect
	github.com/stretchr/testify v1.11.1 // indirect
	github.com/tidwall/pretty v1.3.0 // indirect
	golang.org/x/mod v0.39.0 // indirect
	golang.org/x/sync v0.22.0 // indirect
	golang.org/x/sys v0.47.0 // indirect
)

require (
	github.com/alekzonder/tariboy/next/libs/diagnostickit v0.0.0-20261217102703-7802524e0829 // indirect
	github.com/alekzonder/tariboy/next/libs/harnesskit v0.0.0-20261228135358-e343d5030e68
	github.com/alekzonder/tariboy/next/libs/skillkit v0.0.0-20261228133202-1a40e2d4b808
	golang.org/x/text v0.37.0 // indirect
	gopkg.in/yaml.v3 v3.0.1
)

replace github.com/alekzonder/tariboy/next/libs/imagekit => ../../libs/imagekit

replace github.com/alekzonder/tariboy/next/libs/diagnostickit => ../../libs/diagnostickit

replace github.com/alekzonder/tariboy/next/libs/harnesskit => ../../libs/harnesskit

replace github.com/alekzonder/tariboy/next/libs/skillkit => ../../libs/skillkit
