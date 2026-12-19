---
title: "Download"
weight: 30
---

# Download

## From Links:

{{< hint info >}}
Get message links from "Copy Link" button in official clients.
{{< /hint >}}

{{< include "snippets/link.md" >}}

{{< command >}}
tdl dl -u https://t.me/tdl/1 -u https://t.me/tdl/2
{{< /command >}}

## From JSON:

There are two ways to export the JSON you need:

{{< tabs "json" >}}
{{< tab "tdl" >}}
This is especially for protected chats and more powerful than the desktop client.

Please refer to [Export Messages](/guide/tools/export-messages)
{{< /tab >}}

{{< tab "Desktop Client" >}}

1. Choose the dialog you want to export, and click the three dots in the upper right corner, then
   click `Export Chat History`.
2. Uncheck all boxes(you don't need to download them now) and set `Size Limit` to minimum
3. Set Format to `JSON` and select the time period you need.
4. Export it! And `result.json` is what you need.
   {{< /tab >}}
   {{< /tabs >}}

{{< command >}}
tdl dl -f result1.json -f result2.json
{{< /command >}}

## Paid media

Use the built-in downloader to download paid media that your Telegram account has unlocked. Pass a message link to `tdl dl -u`, or export the chat and pass the JSON file to `tdl dl -f`.

{{< command >}}
tdl chat export -c CHAT -f PaidMedia
tdl dl -f tdl-export.json
{{< /command >}}

The downloader skips locked previews. If a paid message contains multiple items, tdl adds each file's position before its extension to keep the names distinct. When you resume, tdl skips the files it already completed.

## Combine Sources:

{{< command >}}
tdl dl \
-u https://t.me/tdl/1 -u https://t.me/tdl/2 \
-f result1.json -f result2.json
{{< /command >}}

## Custom Destination:

Download files to custom directory

{{< command >}}
tdl dl -u https://t.me/tdl/1 -d /path/to/dir
{{< /command >}}

## Custom Parameters:

Download with 8 threads per task, 4 concurrent tasks:

{{< command >}}
tdl dl -u https://t.me/tdl/1 -t 8 -l 4
{{< /command >}}

## Descending Order:

Download files in descending order(from newest to oldest)

{{< hint warning >}}
Different order will affect resuming download
{{< /hint >}}

{{< command >}}
tdl dl -f result.json --desc
{{< /command >}}

## Video Quality

Set `--video-quality` to `original` (default) or a positive integer optionally followed by `p` or `P`. The number is the shorter side of the video in pixels, for example `480`, `720p` or `1080p`. Available resolutions depend on the versions Telegram provides for each video.

By default, tdl downloads the original file attached to the message. If you specify a resolution, tdl looks for an exact match. If that resolution is unavailable, it picks the highest available resolution below the target, or the lowest above it if there is no lower option. Alternate versions include their resolution in the filename, such as `video_480p.mp4`.

{{< command >}}
tdl dl -u https://t.me/tdl/1 --video-quality 720p
tdl dl -u https://t.me/tdl/1 --video-quality original
{{< /command >}}

Use the same video quality when resuming a download with `--continue`.

## MIME Detection:

If the file extension is not matched with the MIME type, tdl will rename the file with the correct extension.

{{< hint warning >}}
Side effect: like `.apk` file, it will be renamed to `.zip`.
{{< /hint >}}

{{< command >}}
tdl dl -u https://t.me/tdl/1 --rewrite-ext
{{< /command >}}

## Album/Grouped Detection

Automatically detect if the message is an album/grouped message and download all of them.

{{< command >}}
tdl dl -u https://t.me/tdl/1 --group
{{< /command >}}

## Auto Skip

Skip the same files(name and size) when downloading.

{{< command >}}
tdl dl -u https://t.me/tdl/1 --skip-same
{{< /command >}}

## Takeout Session

Download files
with [takeout session](https://arabic-telethon.readthedocs.io/en/stable/extra/examples/telegram-client.html#exporting-messages):

> If you plan to download a lot of media, you may prefer to do this within a takeout session. Takeout sessions let you
> export data from your account with lower flood wait limits.

{{< command >}}
tdl dl -u https://t.me/tdl/1 --takeout
{{< /command >}}

## Filters

Download files with extension filters:

{{< hint warning >}}
Both filters match the file name extension regardless of case, without checking the MIME type.

You cannot combine `-i` (`--include`) and `-e` (`--exclude`).
{{< /hint >}}

Include files with `.jpg` or `.png` extensions, including `.JPG` and `.PNG`:

{{< command >}}
tdl dl -u https://t.me/tdl/1 -i jpg,png
{{< /command >}}

Exclude files with `.mp4` or `.flv` extensions:

{{< command >}}
tdl dl -u https://t.me/tdl/1 -e mp4,flv
{{< /command >}}

## Name Template

Download with custom file name template:

Please refer to [Template Guide](/guide/template) for more details.

{{< command >}}
tdl dl -u https://t.me/tdl/1 \
--template "{{ .DialogID }}_{{ .MessageID }}_{{ .DownloadDate }}_{{ .FileName }}"
{{< /command >}}

## Resume/Restart

Resume without UI interaction:

{{< command >}}
tdl dl -u https://t.me/tdl/1 --continue
{{< /command >}}

Restart without UI interaction:

{{< command >}}
tdl dl -u https://t.me/tdl/1 --restart
{{< /command >}}

## Serve

Expose the files as an HTTP server instead of downloading them with built-in downloader

{{< hint info >}}
This is useful when you want to download files with a download manager like `aria2`/`wget`/`axel`/`IDM`...
{{< /hint >}}

{{< command >}}
tdl dl -u https://t.me/tdl/1 --serve
{{< /command >}}

With custom port:

{{< command >}}
tdl dl -u https://t.me/tdl/1 --serve --port 8081
{{< /command >}}
