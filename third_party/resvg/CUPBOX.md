# Cupbox 的 resvg 包装 fork

基于 [github.com/xo/resvg](https://github.com/xo/resvg) **v0.13.0**（MIT，见同目录 `LICENSE`），只复制了 Go 包装本身：`resvg.go`、`link_*.go`、`libresvg/resvg.h` 和 `go.mod`。预编译的静态库仍来自上游的 `github.com/xo/resvg/libresvg/<平台>` 模块（v0.49.0），不在仓库里。`go.mod` 里用 `replace github.com/xo/resvg => ./third_party/resvg` 指过来。

只改一处：

| 文件 | 改动 |
| --- | --- |
| `resvg.go` | 上游在包初始化时 `var Default = New()`，而 `New()` 默认 `resvg_options_load_system_fonts`——**每次启动都扫描全部系统字体**，本机 18ms（`GODEBUG=inittrace=1` 里 `init github.com/xo/resvg ... 18 ms clock`），字体多的机器更久，打开视频也要付。改成 `sync.OnceValue` 懒加载的 `defaultRenderer()`，导出的 `Default` 去掉（Cupbox 不用它，`decodeSVG` 自己按需传字体文件）。 |
| `go.mod` | 去掉上游仅供本仓库开发用的 `replace ./libresvg/...` 块。 |

升级上游时：复制新版的这几个文件，重放上面两处改动。
