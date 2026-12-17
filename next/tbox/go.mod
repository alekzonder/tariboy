module github.com/alekzonder/tariboy/next/tbox

go 1.26.3

require (
	github.com/alekzonder/tariboy/next/libs/imagekit v0.0.0-20261217151711-25227060bf34
	golang.org/x/sys v0.44.0
	golang.org/x/term v0.43.0
)

require (
	github.com/alekzonder/tariboy/next/libs/diagnostickit v0.0.0-20261217102703-7802524e0829
	golang.org/x/text v0.37.0 // indirect
	gopkg.in/yaml.v3 v3.0.1 // indirect
)

replace github.com/alekzonder/tariboy/next/libs/imagekit => ../libs/imagekit

replace github.com/alekzonder/tariboy/next/libs/diagnostickit => ../libs/diagnostickit
