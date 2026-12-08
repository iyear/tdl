package filterMap

import (
	"strings"

	"github.com/iyear/tdl/core/util/fsutil"
)

func New(data []string, keyFn func(key string) string) map[string]struct{} {
	m := make(map[string]struct{})
	for _, v := range data {
		m[keyFn(v)] = struct{}{}
	}
	return m
}

// Extensions matches file extensions without regard to case.
type Extensions map[string]struct{}

// NewExtensions builds a filter from extensions with or without a leading dot.
func NewExtensions(exts []string) Extensions {
	return New(exts, func(ext string) string {
		return strings.ToLower(fsutil.AddPrefixDot(ext))
	})
}

// Contains reports whether an extension returned by filepath.Ext matches the filter.
func (e Extensions) Contains(ext string) bool {
	_, ok := e[strings.ToLower(ext)]
	return ok
}
