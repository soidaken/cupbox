# Cupbox

双击视频或图片就播的 Windows 播放器：无边框、无按钮、没有界面，只有画面和一层会在需要时出现的浮层。图片在固定的 4:3 窗口里整幅显示，左右键翻同一文件夹里的图。

- 打开快：进程启动到画面上屏约 0.13–0.15 秒（1080p 视频、图片、GIF 都是，见下文「启动」）
- 无边框窗口，按视频原始分辨率弹出（超出屏幕时等比缩小），圆角、无系统细边框；`Ctrl+滚轮`（或 `Ctrl+=` / `Ctrl+-`）以窗口中心等比缩放窗口，`T` 窗口置顶
- 浮层：鼠标移动时出现，静止 2 秒淡出，暂停时一直显示。顶部是文件名和帧率、原始分辨率、视频/音频码率、硬解/软解；底部是进度条、时间、音量和「循环」标签。指针停在进度条上会预览落点时间，暂停时时间前有暂停标记
- 键盘：`空格` 播放/暂停，`←` `→` 跳 2 秒，`↑` `↓` / 滚轮 调音量，`M` 静音，`L` 循环开关，`A` `D` 上一帧/下一帧（自动暂停，按住则先慢后快、逐步跨帧扫描；此时只显示底部居中的「当前帧 / 总帧数」），`PgUp` `PgDn`（或鼠标侧键）同文件夹上一个/下一个视频，双击 / `F` / `Enter` 全屏，`F1` 快捷键一览，`Esc` 退出；右键拖动移动窗口
- 音量、静音、循环开关会记住，下次打开沿用（`%LOCALAPPDATA%\Cupbox\settings.json`）
- 循环播放：默认开启；开着时播完自动从头继续
- 播放结束：关掉循环后，最后一帧模糊压暗作背景，提示「按空格键重新播放」，同文件夹还有别的视频时提示 `PgUp` / `PgDn` 换一个
- 字体渲染的 ASS/SRT 字幕（外挂 `.srt` + 容器内嵌 ass/subrip/movtext/webvtt/pgs/dvd/dvb 字幕轨）
- 图片：PNG、JPEG、WebP、GIF（含动画）、ICO、SVG。所有图片都在同一个固定的 4:3 窗口（960×720，屏幕小就等比缩小）里打开，整幅适应窗口；顶部显示文件名和「第几张 / 共几张」，底部显示格式、分辨率、文件大小、位深度、压缩方式，GIF 另显示帧数和平均帧率
- 看图：`←` `→` / `PgUp` `PgDn` / 鼠标侧键 翻同文件夹的上一张/下一张（按住连续翻，前后两张提前在后台解好，翻页即出），`Home` `End` 第一张/最后一张，`滚轮` 以指针为中心平滑缩放，`空格` / `0` 在「适应窗口」和 1:1 之间切换，`R` / `Shift+R` 顺/逆时针旋转 90°（只转显示，不改文件），放大后左键拖动平移、右键拖动移动窗口；打不开的文件自动跳过并提示
- 拖动窗口直接跟手，拖入文件立即切换（打不开时在画面上方提示，不打断正在播放的内容），纯音频文件静默忽略；任务栏和 Alt+Tab 显示当前文件名
- 安装包注册 16 种视频扩展和 7 种图片扩展的「打开方式」，按用户安装，不需要管理员权限

Win32 窗口、D3D11 渲染和 WASAPI 音频来自 [mygo](https://github.com/egoist/mygo)（仓库里带一份改过的 v0.5.5，见 [third_party/mygo/CUPBOX.md](third_party/mygo/CUPBOX.md)）；视频解码用 FFmpeg 的最小共享构建（见 [third_party/ffmpeg](third_party/ffmpeg/README.md)）；图片用 Go 标准库加 `x/image/webp`，SVG 用 [resvg](https://github.com/linebender/resvg) 的 C API（`github.com/xo/resvg`：MIT 的 Go 包装 + 随模块带来的预编译静态库，走仓库已有的 cgo 工具链，不需要额外的 DLL；包装层带一份改过的副本，去掉了包初始化时扫描全部系统字体，见 [third_party/resvg/CUPBOX.md](third_party/resvg/CUPBOX.md)）。

## 构建

需要 Go 1.27+，以及构建安装包时的 NSIS（`C:\Program Files (x86)\NSIS`）。FFmpeg 的头文件、导入库和 DLL 已经在 `third_party/`，不需要另外装。

```powershell
powershell packaging\build.ps1     # cupbox.exe + dist\Cupbox-Setup-0.3.0.exe + dist\Cupbox-0.3.0-portable.zip
go build -o cupbox.exe .           # 只出主程序（先跑一次 build.ps1 准备好 .tools\ffmpeg-min）
```

`packaging/build.ps1` 会把 `third_party/ffmpeg` 复制到 `.tools/ffmpeg-min`（cgo 的固定路径），并把运行时 DLL 拷到仓库根目录——测试和直接运行都靠根目录的 DLL。

## 测试

```powershell
$env:PATH="$PWD;$env:PATH"; go test ./...
```

`PATH` 里的仓库根目录是给测试进程找 FFmpeg DLL 用的。测试用的视频是 `testdata/media` 里几千字节的合成片段（h264/hevc/mpeg2/mpeg4/vp8/wmv/flv/mp4/mkv/ts/avi/webm，含带音轨、VFR、内嵌字幕几种），由 [testdata/media/generate.ps1](testdata/media/generate.ps1) 生成；新增格式时跑一次即可。图片的测试素材由 `photo_test.go` 里的代码直接生成（PNG/JPEG/GIF/ICO/SVG 都在内存里编出来），不需要额外的文件。

## CI

`.github/workflows/build.yml`：每次 push 和 PR 在 `windows-latest` 上构建、跑测试，产物作为 artifact 上传；打 `v*` 标签时自动发 Release，附上安装包和便携版 zip。

## 启动

从双击到画面上屏，主要是三件事并行：

- **D3D11 设备在 main 一进门就放到后台去建**（驱动要 120–190ms，是首帧前最慢的一步），只有真要硬解（1080p 以上）的视频才等它；视频先按 CPU 打开，需要硬解时再用设备重开一次（几毫秒）。
- **窗口先在内存里画首帧**（`MYGO_GPU=lateGPU`），150ms 后 GPU 渲染器接管，那时设备通常已经建好。软解的视频、图片、GIF、空窗口都这样；硬解的视频画面在显卡纹理里，仍从第一帧就用 GPU。
- **启动日志由后台 goroutine 写**：建目录、清旧日志、开文件原来在首帧路径上要 25–40ms。

另外 resvg 包装原本在包初始化时扫描全部系统字体（本机 18ms，打开视频也要付），现在只在真打开带文字的 SVG 时按需加载几种字体。

实测（本机，进程启动 → 窗口中心出现画面，5 次中位数）：

| 打开 | 优化前 | 优化后 |
| --- | --- | --- |
| 1080p 视频 | 330ms | 149ms |
| 720p 视频（带音轨） | 325ms | 144ms |
| JPEG | 161ms | 136ms |
| GIF | 318ms | 130ms |
| 空窗口 | 149ms | 133ms |

## 启动日志

程序默认在 `%LOCALAPPDATA%\Cupbox\logs` 保留最近 20 次启动的分段日志（打开视频、首帧解码、窗口创建、首帧上屏、音频时钟接管等），每份上限 64KB。定位「第一次启动慢」这类问题用得上；设 `CUPBOX_LOG=<路径>` 可换成完整调试日志。

## 硬件解码

**1080p 及以下（按像素数，竖屏 1080×1920 也算）软解；更高分辨率优先硬解，软解兜底。** 硬解时画面全程留在显卡上（零拷贝）：FFmpeg 在渲染器同一个 D3D11 设备上用 D3D11VA 解码，显示时由显卡的视频处理器把 NV12/P010 直接转成 BGRA 纹理，mygo 直接采样这张纹理，不回读、不在 CPU 上转色、不重新上传。实测 4K60 HEVC 播 16 秒，进程 CPU 时间从软解的 16.8s 降到 1.1s，0 丢帧。

驱动不接受的流、显卡中途出错，都会在当前帧无缝退回软解；没有显卡（只有 WARP 软件光栅）时直接软解。

- `CUPBOX_HW=off` 强制软解
- `CUPBOX_HW=on` 强制走设备
- 不设：自动（1080p 以上、有显卡时零拷贝硬解，其余软解）

## 目录

```
main.go              窗口、绘制、交互、播放循环
controls.go          按键动作：翻文件夹、音量/静音、置顶、窗口缩放、旋转、提示
osd.go               浮层顶栏、提示气泡、快捷键面板
nav.go               文件夹列表（资源管理器式自然排序）与图片预读缓存
gpu.go               D3D11 设备后台预建、按需等待
settings.go          音量/静音/循环的持久化
photo.go             图片的读取、元数据（位深度/压缩）、GIF 合成与 SVG 光栅化
photoview.go         图片的缩放、平移与底部信息浮层
startup.go           启动分段日志
decoder/             FFmpeg 封装：视频帧、音频 PCM、字幕轨、容器元数据
subtitle.go          SRT/ASS 解析与渲染
input.go             输入状态
packaging/           NSIS 脚本与打包脚本
testdata/media/      测试素材与生成脚本
third_party/         预编译 FFmpeg（LGPL）与 MSYS2 运行时 DLL；mygo 的 fork（零拷贝纹理、lateGPU）；resvg Go 包装的 fork（不在初始化时扫字体）
```

## 许可

Cupbox 自身以 MIT 许可证发布，见 [LICENSE](LICENSE)。

FFmpeg 以 LGPL v2.1+ 动态链接使用，许可证与声明随安装包发布：`packaging/LICENSE-FFmpeg-LGPLv2.1.txt`、`packaging/NOTICE.txt`；MSYS2 的两个运行时 DLL 分别来自 zlib 许可证与 mingw-w64。
