module cupbox

go 1.27.1

require (
	github.com/disintegration/imaging v1.6.2
	github.com/egoist/mygo v0.5.5
	github.com/xo/resvg v0.13.0
	golang.org/x/image v0.46.0
	golang.org/x/text v0.43.0
)

require (
	github.com/ebitengine/purego v0.11.1 // indirect
	github.com/go-text/typesetting v0.3.5 // indirect
	github.com/xo/resvg/libresvg/darwin_amd64 v0.49.0 // indirect
	github.com/xo/resvg/libresvg/darwin_arm64 v0.49.0 // indirect
	github.com/xo/resvg/libresvg/freebsd_amd64 v0.49.0 // indirect
	github.com/xo/resvg/libresvg/linux_amd64 v0.49.0 // indirect
	github.com/xo/resvg/libresvg/linux_amd64_musl v0.49.0 // indirect
	github.com/xo/resvg/libresvg/linux_arm v0.49.0 // indirect
	github.com/xo/resvg/libresvg/linux_arm64 v0.49.0 // indirect
	github.com/xo/resvg/libresvg/linux_arm64_musl v0.49.0 // indirect
	github.com/xo/resvg/libresvg/windows_amd64 v0.49.0 // indirect
	github.com/xo/resvg/libresvg/windows_arm64 v0.49.0 // indirect
)

replace github.com/egoist/mygo => ./third_party/mygo

replace github.com/xo/resvg => ./third_party/resvg
