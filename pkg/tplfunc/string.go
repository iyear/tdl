package tplfunc

import (
	"math"
	"path/filepath"
	"regexp"
	"strings"
	"text/template"

	"github.com/flytam/filenamify"
	"github.com/iancoleman/strcase"
)

var String = []Func{
	Repeat(), Replace(),
	ToUpper(), ToLower(),
	SnakeCase(), CamelCase(), KebabCase(),
	Filenamify(),
}

func Repeat() Func {
	return func(funcMap template.FuncMap) {
		funcMap["repeat"] = func(s string, n int) string {
			return strings.Repeat(s, n)
		}
	}
}

func Replace() Func {
	return func(funcMap template.FuncMap) {
		funcMap["replace"] = func(s string, pairs ...string) string {
			return strings.NewReplacer(pairs...).Replace(s)
		}
	}
}

func ToUpper() Func {
	return func(funcMap template.FuncMap) {
		funcMap["upper"] = strings.ToUpper
	}
}

func ToLower() Func {
	return func(funcMap template.FuncMap) {
		funcMap["lower"] = strings.ToLower
	}
}

func SnakeCase() Func {
	return func(funcMap template.FuncMap) {
		funcMap["snakecase"] = func(s string) string {
			return strcase.ToSnake(s)
		}
	}
}

func CamelCase() Func {
	return func(funcMap template.FuncMap) {
		funcMap["camelcase"] = func(s string) string {
			return strcase.ToCamel(s)
		}
	}
}

func KebabCase() Func {
	return func(funcMap template.FuncMap) {
		funcMap["kebabcase"] = func(s string) string {
			return strcase.ToKebab(s)
		}
	}
}

func Filenamify() Func {
	return func(funcMap template.FuncMap) {
		funcMap["filenamify"] = func(s string, maxLength ...int) string {
			if len(maxLength) > 1 {
				return "invalid-MaxLength"
			}
			limit := filenamify.MAX_FILENAME_LENGTH
			if len(maxLength) > 0 && maxLength[0] > 0 {
				limit = maxLength[0]
			}
			res, err := filenamify.FilenamifyV2(s, func(options *filenamify.Options) {
				options.MaxLength = math.MaxInt32 // cut below, to keep the extension
			})
			if err != nil || res == "" {
				return "invalid-filename"
			}
			return truncateFilename(res, limit)
		}
	}
}

// reFileExt matches a file extension, but not the text after the last dot of a sentence.
var reFileExt = regexp.MustCompile(`^\.[0-9A-Za-z]{1,8}$`)

// truncateFilename limits name to limit characters. If name has a file extension
// that fits, the characters before the extension are cut.
func truncateFilename(name string, limit int) string {
	runes := []rune(name)
	if len(runes) <= limit {
		return name
	}

	ext := filepath.Ext(name)
	if !reFileExt.MatchString(ext) || len(ext) >= limit {
		ext = ""
	}
	return string(runes[:limit-len(ext)]) + ext
}
