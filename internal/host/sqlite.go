package host

import (
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
)

// URI escapes literal %, #, spaces and Unicode; drive paths must have an empty
// authority (file:///C:/...), not a URL host named C:.
func SQLiteURI(path, options string) string {
	path = filepath.ToSlash(path)
	if runtime.GOOS == "windows" && filepath.VolumeName(filepath.FromSlash(path)) != "" && !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return (&url.URL{Scheme: "file", Path: path}).String() + "?" + options
}
