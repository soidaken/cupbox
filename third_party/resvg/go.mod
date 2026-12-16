module github.com/xo/resvg

go 1.25

// One module per platform, each holding just that target's static archive and
// the #cgo LDFLAGS naming it. They are required here so `go mod tidy` keeps
// them pinned for every platform, but only the one matching GOOS/GOARCH is
// ever downloaded: the imports live in build-tagged link_*.go files, and the
// go command fetches a module's zip only when a package it provides is
// actually in the build. A linux/amd64 build pulls ~37 MiB, not the ~184 MiB
// all six come to. See libresvg/README.md.
//
// Each platform module is tagged with the same version as the vendored resvg
// release it carries (see version.txt at the repository root), not an
// independent version of its own -- there is exactly one version number to
// track, not two.
require (
	github.com/xo/resvg/libresvg/darwin_amd64 v0.49.0
	github.com/xo/resvg/libresvg/darwin_arm64 v0.49.0
	github.com/xo/resvg/libresvg/freebsd_amd64 v0.49.0
	github.com/xo/resvg/libresvg/linux_amd64 v0.49.0
	// linux_amd64_musl is gated behind a manual `musl` build tag, not a
	// GOOS/GOARCH pair go mod tidy enumerates on its own, so it has to be
	// kept here by hand -- tidy won't discover or re-add it itself. See
	// "musl (Alpine, static linux)" in libresvg/README.md.
	github.com/xo/resvg/libresvg/linux_amd64_musl v0.49.0
	github.com/xo/resvg/libresvg/linux_arm v0.49.0
	github.com/xo/resvg/libresvg/linux_arm64 v0.49.0
	// linux_arm64_musl is gated behind the manual `musl` build tag, like
	// linux_amd64_musl above, so it is kept here by hand as well.
	github.com/xo/resvg/libresvg/linux_arm64_musl v0.49.0
	github.com/xo/resvg/libresvg/windows_amd64 v0.49.0
	github.com/xo/resvg/libresvg/windows_arm64 v0.49.0
)
