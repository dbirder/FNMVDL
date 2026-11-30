<p align="center"><img src="web/icon.svg" width="72" height="72" alt=""></p>

# 视频嗅探下载器

在飞牛 fnOS 上查找网页播放请求里的 MP4 和 HLS 点播地址，选中后交给 NAS 下载。桌面工作台与手机浏览器共用下载队列和文件库。

**项目维护者** dbirder · **源码许可证** [MIT](LICENSE)

[安装与使用](#安装与使用) · [从源码构建](#从源码构建) · [常见问题](#常见问题) · [更新记录](CHANGELOG.md)

## 界面预览

![视频嗅探下载器的雷达、结果列表、下载队列和文件库](docs/workbench.png)

截图使用示例数据。

[下载独立交互原型](demos/radar-workbench.html)，保存 HTML 文件后用浏览器打开，可用模拟数据体验雷达、选择和下载交互。

## 功能

- **雷达嗅探**在浏览器实际捕获媒体请求时点亮标记，点击亮点或结果列表即可选中对应地址。支持提交网页、MP4 直链和 m3u8 点播地址。
- **下载队列**显示传输量、速度或分片进度。支持按加入时间排序、暂停、从头重试和清理历史。HLS 点播保存为 MP4。
- **文件库**从 NAS 下载目录读取已保存的视频，支持在线播放和保存到设备。清理历史仅处理任务记录。
- **手机访问**使用同一个飞牛网关入口，底部导航可切换嗅探、队列和文件。

## 安装与使用

1. [从源码构建](#从源码构建)，按 NAS 架构选择 `dist/` 中的 `fnmvdl-<版本>-x86.fpk` 或 `fnmvdl-<版本>-arm.fpk`。前者用于 x86_64，后者用于 ARM64。
2. 在飞牛「应用中心 → 手动安装」上传 FPK，然后从飞牛桌面打开「视频嗅探下载器」。项目脚本生成的是本地调试包。
3. 粘贴网页地址或媒体直链，点「开始嗅探」，选中结果后点「下载所选视频」。成品位于「文件管理 → 应用文件 → fnmvdl → downloads」。

手机可在能够访问 NAS 的网络中登录飞牛管理员账号，再打开飞牛访问地址下的 `/app/fnmvdl/`。例如 `https://nas.example/app/fnmvdl/`，使用你自己的 NAS 地址和端口。

主要流程已在 x86 上的飞牛 fnOS 真机验证。构建脚本提供 ARM64 产物，ARM64 安装和运行仍需在对应设备上验证。

## 从源码构建

准备 Go 1.25 或更新版本、Bash、`curl`、`shasum`、`tar`、`xz`、`unzip`、Docker，以及飞牛打包工具 fnpack 1.3.3。首次构建会下载媒体工具和浏览器，并用 Debian 容器收集浏览器动态库。跨架构构建时，Docker 需能运行目标平台的 Linux 容器。 [飞牛开发文档](https://developer.fnnas.com/docs/guide/) · [fnpack 文档镜像](https://github.com/ckcoding/fnnas-docs/blob/main/docs/cli/fnpack.md)

```bash
# 构建 x86_64 和 ARM64 调试包
./scripts/build-fpk.sh amd64
./scripts/build-fpk.sh arm64

# fnpack 不在 PATH 中时指定安装路径
FNPACK=/path/to/fnpack ./scripts/build-fpk.sh amd64
```

安装包写入 `dist/`。可通过 `FNMVDL_MEDIA_CACHE` 和 `FNMVDL_BROWSER_CACHE` 指定依赖缓存路径。

### 本地运行

Go 服务直接嵌入前端文件，本地开发可使用回环地址。

```bash
mkdir -p downloads
go run . -listen 127.0.0.1:8787 -downloads ./downloads
```

在浏览器访问 `http://127.0.0.1:8787/app/fnmvdl/`。需要浏览器嗅探、HLS 合并和站点解析时，将 `chrome-headless-shell`、`ffmpeg` 和 `yt-dlp` 放在 `PATH` 中，也可以用 `-browser`、`-ffmpeg` 和 `-yt-dlp` 指定路径。

```bash
go test -race ./...
go vet ./...
```

### 项目结构

| 路径 | 用途 |
| --- | --- |
| `*.go` | 网关服务、浏览器嗅探、媒体下载和任务历史 |
| `web/` | 桌面与移动端共用的 Web 界面 |
| `package/` | 飞牛应用清单、生命周期脚本、应用图标与权限声明 |
| `scripts/` | 上游依赖校验和 x86_64、ARM64 FPK 构建 |
| `demos/` | 独立交互原型 |
| `docs/` | 项目说明配图 |

## 常见问题

**为什么有些页面找不到视频？** 嗅探使用独立的临时浏览器会话，尝试播放并记录媒体请求。只在登录后开放的页面、需要验证码的页面和 DRM 视频可能无法下载。当前 HLS 下载面向已结束的点播播放列表。请仅下载有权限保存的媒体。

**暂停后能断点续传吗？** 当前暂停会结束本次传输，重试从头开始。任务历史会保存文件名、状态和时间。应用重启时，未完成的任务会标记为中断，可重新嗅探后下载。来源 URL、请求头和浏览器 Cookie 不写入任务历史。

**发布 GitHub 版本时需要区分什么？** 源码按 MIT 发布。构建出的 FPK 另包含 Chrome Headless Shell、FFmpeg、yt-dlp 和其他运行库，公开提供完整二进制包前应按对应组件的分发条款核对许可声明和适用的源码提供方式。 [第三方组件说明](THIRD_PARTY_NOTICES.md)

反馈问题时可提交 fnOS 版本、CPU 架构、应用版本和复现步骤。带认证信息的地址、Cookie 和内网配置请从公开反馈中删去。
