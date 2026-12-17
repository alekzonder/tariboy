module github.com/alekzonder/tariboy/next/libs/imagekit

go 1.26.3

require (
	github.com/alekzonder/tariboy/next/libs/diagnostickit v0.0.0-20261217102703-7802524e0829
	golang.org/x/sys v0.44.0
	golang.org/x/text v0.37.0
	gopkg.in/yaml.v3 v3.0.1
)

replace github.com/alekzonder/tariboy/next/libs/diagnostickit => ../diagnostickit
