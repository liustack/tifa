package tifa

import (
	"time"

	icontent "github.com/liustack/tifa/internal/content"
	"github.com/liustack/tifa/internal/core"
)

// Sitemap is what the app says about its pages, which sitemap.xml, llms.txt, llms-full.txt and the
// Markdown versions of the pages are made from. See SetSitemap. The pages without parameters are
// in it without being listed.
type Sitemap struct {
	// Name is the name of the site, the title of llms.txt. Empty, it is the host of site.url.
	Name string
	// Summary is one or two sentences about the site, the summary of llms.txt.
	Summary string
	// Exclude lists route patterns, as c.Pattern() writes them, such as "/projects/{project}" or
	// "/login". Each leaves out its pages and the pages below it.
	Exclude []string
	// Pages lists the pages of the routes with parameters, and the pages without parameters that
	// need a title, a date or a Markdown version.
	Pages []SitemapPage
}

// SitemapPage is one page of a Sitemap.
type SitemapPage struct {
	// Language is the language of the page: one of the languages of its area, "" on a site without
	// languages and for a page outside every area.
	Language string
	// Path is the path of the page as a visitor sees it, escaped, without the language prefix and
	// the query, as in Alternate: "/blog/hello-world".
	Path string
	// Modified is when the page last changed, the lastmod of the sitemap. Zero leaves it out.
	Modified time.Time
	// Title and Description name and describe the page in llms.txt. Without a Title the home page
	// is named after the site (Sitemap.Name, else the host of site.url), and any other page by its path.
	Title       string
	Description string
	// Content is the entry of a content collection the page shows, such as a post read from
	// Blog.Get: any value of a type that embeds content.Entry. With it the page has a Markdown
	// version at its path with .md, and its text is in llms-full.txt.
	Content icontent.Entry
	// Alternates lists the versions of the page in each language, itself included, as
	// c.SetAlternates takes them. Empty, the page is in every language of its area at the same path.
	Alternates []Alternate
}

// SetSitemap sets the function that lists the pages of the site. With site.url set, the program
// answers /sitemap.xml, /robots.txt, /llms.txt and /llms-full.txt, and the Markdown version of a
// page whose SitemapPage has Content at its path with .md (/index.md for the home page). The pages
// without parameters are in the sitemap without it. The function runs on each request for those
// files, so pages that a date publishes show up at that date. An error it returns, a Path that
// matches no page and a page with parameters that is neither listed nor excluded answer 500.
// Call it in OnStart: it panics once the server listens. nil removes it.
func SetSitemap(f func(c *Ctx) (Sitemap, error)) {
	if f == nil {
		core.SetSitemap(nil) // an untyped nil, so that the server sees no function
		return
	}
	core.SetSitemap(f)
}
