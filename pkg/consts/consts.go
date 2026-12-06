package consts

import (
	"os"
	"path/filepath"
)

func resolveDataDir(homeDir, override string) string {
	if override != "" {
		return override
	}
	return filepath.Join(homeDir, ".tdl")
}

func init() {
	dir, err := os.UserHomeDir()
	if err != nil {
		panic(err)
	}

	HomeDir = dir
	DataDir = resolveDataDir(dir, os.Getenv("TDL_DATA_DIR"))
	LogPath = filepath.Join(DataDir, "log")
	ExtensionsPath = filepath.Join(DataDir, "extensions")
	ExtensionsDataPath = filepath.Join(ExtensionsPath, "data")

	for _, p := range []string{DataDir, ExtensionsPath, ExtensionsDataPath} {
		if err = os.MkdirAll(p, 0o755); err != nil {
			panic(err)
		}
	}
}
