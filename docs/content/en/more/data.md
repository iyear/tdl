---
title: "Data"
weight: 30
---

# Data

Your account information will be stored in the `~/.tdl` directory by default.

Log files will be stored in the `~/.tdl/log` directory.

Set `TDL_DATA_DIR` to use a different directory for account storage, logs, and extensions:

```sh
TDL_DATA_DIR=/path/to/tdl-data tdl login
```

To keep an existing session, move the contents of `~/.tdl` to the new location before starting tdl.
