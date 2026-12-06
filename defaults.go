package main

import _ "embed"

//go:embed stignore.template
var ignoreTemplate string

// Release builds set the package version at link time.
var releaseVersion string
