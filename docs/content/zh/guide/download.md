---
title: "下载"
weight: 30
---

# 下载

## 从链接下载：

{{< hint info >}}
点击官方客户端的 "复制链接" 按钮获取消息链接。
{{< /hint >}}

{{< include "snippets/link.md" >}}

{{< command >}}
tdl dl -u https://t.me/tdl/1 -u https://t.me/tdl/2
{{< /command >}}

## 从 JSON 下载：

有两种导出 JSON 文件的方式：

{{< tabs "json" >}}
{{< tab "tdl" >}}
请参考 [导出消息](/zh/guide/tools/export-messages)
{{< /tab >}}

{{< tab "桌面客户端" >}}

1. 选择要导出的对话，点击右上角的三个点，然后点击 `导出聊天历史`。
2. 取消选中所有选项（您现在不需要下载它们），将 `大小限制` 设置为最小值。
3. 设置格式为 `JSON` 并选择您需要的时间段。
4. 导出它！`result.json` 就是您需要的文件。
   {{< /tab >}}
   {{< /tabs >}}

{{< command >}}
tdl dl -f result1.json -f result2.json
{{< /command >}}

## 付费媒体

使用内置下载器下载当前 Telegram 账号已解锁的付费媒体。可以将消息链接交给 `tdl dl -u`，也可以先导出聊天，再用 `tdl dl -f` 读取 JSON 文件。

{{< command >}}
tdl chat export -c CHAT -f PaidMedia
tdl dl -f tdl-export.json
{{< /command >}}

下载器会跳过未解锁的预览。一条付费消息含有多个媒体项时，tdl 会在扩展名前加上该文件在消息中的序号，避免同名覆盖。继续下载时，tdl 会跳过已完成的文件。

## 合并下载：

{{< command >}}
tdl dl \
-u https://t.me/tdl/1 -u https://t.me/tdl/2 \
-f result1.json -f result2.json
{{< /command >}}

## 自定义目录：

将文件下载到自定义目录

{{< command >}}
tdl dl -u https://t.me/tdl/1 -d /path/to/dir
{{< /command >}}

## 自定义参数：

使用每个任务8个线程，4个并发任务下载：

{{< command >}}
tdl dl -u https://t.me/tdl/1 -t 8 -l 4
{{< /command >}}

## 反序下载：

按反序下载文件（从最新到最旧）

{{< hint warning >}}
不同的顺序将影响“恢复下载”功能
{{< /hint >}}

{{< command >}}
tdl dl -f result.json --desc
{{< /command >}}

## 视频画质

`--video-quality` 可指定 `original`（默认值），或任意正整数，末尾可加 `p` 或 `P`。数值表示视频短边的像素数，例如 `480`、`720p`、`1080p`。可用画质取决于 Telegram 为该视频提供的版本。

默认下载消息附带的原生文件。指定分辨率时，优先选择与目标匹配的版本。缺少目标画质时，先选低于目标的最高一档；没有更低画质时，再选高于目标的最低一档。备用版本的文件名带有实际画质后缀，例如 `video_480p.mp4`。

{{< command >}}
tdl dl -u https://t.me/tdl/1 --video-quality 720p
tdl dl -u https://t.me/tdl/1 --video-quality original
{{< /command >}}

使用 `--continue` 时，请沿用上次下载的画质参数。

## MIME 探测：

如果文件扩展名与 MIME 类型不匹配，tdl将使用正确的扩展名重命名文件。

{{< hint warning >}}
副作用：例如 `.apk` 文件将被重命名为 `.zip`。
{{< /hint >}}

{{< command >}}
tdl dl -u https://t.me/tdl/1 --rewrite-ext
{{< /command >}}

## 相册/组合消息探测

自动检测消息是否为相册/组合消息，并下载相应的所有文件。

{{< command >}}
tdl dl -u https://t.me/tdl/1 --group
{{< /command >}}

## 自动跳过

在下载时跳过相同的文件（即名称和大小相同）。

{{< command >}}
tdl dl -u https://t.me/tdl/1 --skip-same
{{< /command >}}

## "Takeout" 会话

通过 ["Takeout" 会话](https://arabic-telethon.readthedocs.io/en/stable/extra/examples/telegram-client.html#exporting-messages) 下载文件：

> 如果下载大量媒体，更倾向于使用 "Takeout" 会话，它允许您以较低的速率限制从您的帐户中导出数据。

{{< command >}}
tdl dl -u https://t.me/tdl/1 --takeout
{{< /command >}}

## 过滤器

使用扩展名过滤器下载文件：

{{< hint warning >}}
这两个过滤器都按文件名扩展名匹配，不区分大小写，也不检查 MIME 类型。

`-i`（`--include`）和 `-e`（`--exclude`）不能同时使用。
{{< /hint >}}

只下载扩展名为 `.jpg` 或 `.png` 的文件，包括 `.JPG` 和 `.PNG`：

{{< command >}}
tdl dl -u https://t.me/tdl/1 -i jpg,png
{{< /command >}}

排除扩展名为 `.mp4` 或 `.flv` 的文件：

{{< command >}}
tdl dl -u https://t.me/tdl/1 -e mp4,flv
{{< /command >}}

## 文件名模板

使用自定义文件名模板下载：

请参考 [模板指南](/zh/guide/template) 了解更多。

{{< command >}}
tdl dl -u https://t.me/tdl/1 \
--template "{{ .DialogID }}_{{ .MessageID }}_{{ .DownloadDate }}_{{ .FileName }}"
{{< /command >}}

## 恢复/重新开始下载

在不需要交互的情况下恢复下载：

{{< command >}}
tdl dl -u https://t.me/tdl/1 --continue
{{< /command >}}

在不需要交互的情况下重新开始下载：

{{< command >}}
tdl dl -u https://t.me/tdl/1 --restart
{{< /command >}}

## HTTP 文件服务器

将文件暴露为 HTTP 服务器，而不使用内置下载它们

{{< hint info >}}
当您想要使用下载管理器（如 `aria2`/`wget`/`axel`/`IDM`）下载文件时，适合使用此选项。
{{< /hint >}}

{{< command >}}
tdl dl -u https://t.me/tdl/1 --serve
{{< /command >}}

使用自定义端口：

{{< command >}}
tdl dl -u https://t.me/tdl/1 --serve --port 8081
{{< /command >}}
