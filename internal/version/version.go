// Package version holds the build version of the binary.
package version

// Version is set at build time with -ldflags "-X .../internal/version.Version=<value>".
var Version = "dev"
