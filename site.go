package tifa

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/liustack/tifa/internal/config"
	"github.com/liustack/tifa/internal/langs"
)

// siteURLFlag is set by tifa build and tifa dev with -ldflags -X as "url:" and site.url, so that
// an app without site.url (url:) is told from a program that was built some other way (empty).
var siteURLFlag string

var (
	siteURLOnce sync.Once
	siteURL     string
)

// SiteURL returns site.url of tifa.yaml, the scheme and host the site is served at, without a
// trailing slash, and "" when it is not set. Use it where Go writes a link in full, such as the
// link of an RSS feed or the url of structured data:
//
//	link := tifa.SiteURL() + "/rss.xml"
//
// site.url is read from the project tifa.yaml only. No environment variable, flag or -c file sets
// it at run time, so the value here is the one the program uses for its canonical links, sitemap.xml,
// robots.txt and llms.txt.
//
// It works while the package initializes, so a package-level var may call it. tifa build and
// tifa dev build it into the program. Anywhere else, such as go test and go run, it reads tifa.yaml
// in the module of the current folder, once.
func SiteURL() string {
	siteURLOnce.Do(func() { siteURL = readSiteURL(siteURLFlag, ".") })
	return siteURL
}

// readSiteURL is SiteURL for the value of siteURLFlag, reading the tifa.yaml of the module that
// holds dir when the flag is not set. A tifa.yaml that does not load gives "", as for tifa build,
// which reports the error.
func readSiteURL(flag, dir string) string {
	if url, ok := strings.CutPrefix(flag, "url:"); ok {
		return strings.TrimRight(url, "/")
	}
	root := langs.Module(dir)
	if root == "" {
		return ""
	}
	data, err := os.ReadFile(filepath.Join(root, "tifa.yaml"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return ""
	}
	cfg, _, err := config.Project(data)
	if err != nil {
		return ""
	}
	return cfg.Site.URL
}
