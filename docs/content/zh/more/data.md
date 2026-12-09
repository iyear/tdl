---
title: "数据"
weight: 30
---

# 数据

默认情况下，您的帐户信息将存储在 `~/.tdl` 目录中。

日志文件将存储在 `~/.tdl/log` 目录中。

通过 `TDL_DATA_DIR` 可以为帐户数据、日志和扩展指定其他目录：

```sh
TDL_DATA_DIR=/path/to/tdl-data tdl login
```

如需保留已有登录状态，请在启动 tdl 前将 `~/.tdl` 中的内容移动到新目录。
