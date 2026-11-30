# 第三方组件说明

[MIT](LICENSE) 适用于由 dbirder 发布的本项目源码及随附文档。打包工具获取的组件由各自的权利人提供，适用各自的许可。构建脚本固定了下列媒体工具和浏览器发行物，并校验其 SHA-256。

| 组件 | 当前构建使用的发行物 | 许可与来源 |
| --- | --- | --- |
| Chrome Headless Shell | Chrome for Testing 158.0.8127.88 的 Linux x86_64 和 ARM64 构建 | 上游压缩包包含 `ABOUT` 和 `LICENSE.headless_shell`，打包时一并保留。发布物适用随附条款，Chrome for Testing 工具仓库自身的许可证覆盖该仓库源码。 [下载与版本](https://googlechromelabs.github.io/chrome-for-testing/) · [上游仓库](https://github.com/GoogleChromeLabs/chrome-for-testing) |
| FFmpeg | BtbN `autobuild-2026-11-28-13-45`，`n9.1-6-gb2efecda3d` 的 LGPL 静态构建 | 以发行物随附的许可说明为准。调试包在 `app/licenses/FFmpeg.txt` 保留其许可证。 [上游构建](https://github.com/BtbN/FFmpeg-Builds/releases/tag/autobuild-2026-11-28-13-45) · [对应 FFmpeg 源码](https://github.com/FFmpeg/FFmpeg/tree/b2efecda3d) · [FFmpeg 许可说明](https://ffmpeg.org/legal.html) |
| yt-dlp | 2026.11.23 的 PyInstaller Linux 独立可执行文件 | yt-dlp 项目源码采用 Unlicense，其独立可执行文件的组合发行物采用 GPLv3 或更高版本。 [发行物](https://github.com/yt-dlp/yt-dlp/releases/tag/2026.11.23) · [许可说明](https://github.com/yt-dlp/yt-dlp#licensing) · [第三方声明](https://github.com/yt-dlp/yt-dlp/blob/2026.11.23/THIRD_PARTY_LICENSES.txt) |
| Linux 运行库和字体 | 构建时从 Debian bookworm 容器收集的浏览器动态库及 Liberation 字体 | 各包有各自的版权及许可文件。浏览器目录中的 `lib/installed-packages` 记录收集依赖时的容器包版本，可作为追踪来源的依据。 [Debian 包信息](https://packages.debian.org/bookworm/) |
| Go 与 Go 模块 | Go 标准库，以及 `go.mod` 中声明的 chromedp、cdproto 和 go-json-experiment/json | 打包脚本将 Go 和此次编译实际使用的模块许可证复制到 `app/licenses/`。 [Go](https://go.dev/LICENSE) · [chromedp](https://github.com/chromedp/chromedp) · [cdproto](https://github.com/chromedp/cdproto) · [go-json-experiment](https://github.com/go-json-experiment/json) |

仓库提供项目源码和本地打包脚本。公开分发完整 FPK 时，需按所选二进制的实际发行条件核对其许可证文本、版权声明和适用的对应源码提供方式。统一的 MIT 声明不能覆盖包内各上游组件的条款。

Chrome for Testing 使用固定版本。Google 建议将它用于可信来源的内容。 [Chrome for Testing 文档](https://developer.chrome.com/docs/automation-and-testing/chrome-for-testing)
