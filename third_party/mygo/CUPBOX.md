# Cupbox 的 mygo fork

基于 [github.com/egoist/mygo](https://github.com/egoist/mygo) **v0.5.5**，原样复制后删掉了 `website/ docs/ examples/ packages/ scripts/` 和 JS 工具链文件（构建不用）。`go.mod` 里用 `replace github.com/egoist/mygo => ./third_party/mygo` 指过来。许可证见同目录 `LICENSE`（MIT）。

只为一件事改：让硬解出来的画面留在显卡上，渲染器直接采样（零拷贝）。改动全部在下面几处，升级上游时照着重放即可：

| 文件 | 改动 |
| --- | --- |
| `internal/gpu/d3d11/device/device.go` | 新增 `Shared()`：全进程一个设备，硬件设备优先带 `D3D11_CREATE_DEVICE_VIDEO_SUPPORT`，立 `ID3D10Multithread` 保护；设备被移除（驱动更新、GPU 重置）后下次重建。导出 `Call` 调 COM 方法。 |
| `internal/gpu/d3d11/d3d11.go` | 渲染器改用 `device.Shared()`；`imageView` 遇到 `Image.Texture` 走新的 `textureView`：给外部纹理 AddRef 并建 SRV，随普通图片一起淘汰、释放。 |
| `internal/scene/scene.go` | `Image.Texture` 字段和 `NewTextureImage`。 |
| `internal/raster/raster.go` | 内存绘制（GPU 失败时）遇到纹理图片跳过，不读空的 `Pix`。 |
| `ui/bitmap.go` | `NewTextureBitmap(w, h, tex)`、`TextureChanged()`；纹理位图不做 CPU 缩小层级，`Update` 换回内存图片。 |
| `ui/gpu_windows.go`、`ui/texture_other.go` | `D3D11Device()`：返回共享设备（软件光栅时报错），其它平台报错。 |
| `ui/window.go` | `MYGO_GPU=lateGPU`：首帧先用内存绘制（窗口立刻有画面），`lateGPUDelay`（150ms）后再建 GPU 渲染器，并主动请求那一帧；驱动建 D3D11 设备要 120ms 以上，等等它窗口会先空着。Cupbox 对不需要显卡纹理的首屏都这样用（软解视频、图片、GIF、空窗口），设备已在后台预建，接管时不用现等。 |

和上游的差异可以这样看：

```bash
diff -r "$(go env GOMODCACHE)/github.com/egoist/mygo@v0.5.5" third_party/mygo
```
