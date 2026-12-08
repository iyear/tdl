package up

import (
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/iyear/tdl/core/util/fsutil"
	"github.com/iyear/tdl/pkg/consts"
	"github.com/iyear/tdl/pkg/filterMap"
)

func walk(paths, includes, excludes []string) ([]*File, error) {
	files := make([]*File, 0)

	includesMap := filterMap.NewExtensions(includes)
	excludesMap := filterMap.NewExtensions(excludes)

	for _, path := range paths {
		err := filepath.WalkDir(path, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				return nil
			}

			// process include and exclude
			ext := filepath.Ext(path)
			if len(includesMap) > 0 && !includesMap.Contains(ext) {
				return nil
			}
			if ext == consts.UploadThumbExt || excludesMap.Contains(ext) {
				return nil
			}

			f := File{File: path}
			t := strings.TrimSuffix(path, ext) + consts.UploadThumbExt
			if fsutil.PathExists(t) {
				f.Thumb = t
			}

			files = append(files, &f)
			return nil
		})
		if err != nil {
			return nil, err
		}
	}

	return files, nil
}
