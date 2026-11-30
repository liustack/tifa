// The hooks of the shop: the sitemap at start, the sign-in guard of the workbench, and the error
// page.

package app

import (
	"context"
	"log/slog"
	"net/url"
	"strings"

	"github.com/liustack/tifa"
	"github.com/liustack/tifa/examples/shop"
)

// OnStart lists the products and the journal posts for sitemap.xml and llms.txt.
func OnStart(context.Context) error {
	tifa.SetSitemap(sitemap)
	return nil
}

// OnRequest keeps visitors who are not signed in out of the workbench and the metrics and sends
// them to the sign-in page, which sends them back afterwards. The storefront needs no sign-in.
// It asks which route matched, not what the URL says, since one route has many spellings.
func OnRequest(c *tifa.Ctx, next func(*tifa.Ctx) error) error {
	route := c.Pattern()
	if !shop.Open && (strings.HasPrefix(route, "/projects/") || route == "/metrics") && tifa.Session[shop.Session](c) == nil {
		return tifa.Redirect("/login?next="+url.QueryEscape(c.Request().URL.RequestURI()), 302)
	}
	return next(c)
}

func OnError(c *tifa.Ctx, err error) tifa.Error {
	slog.ErrorContext(c.Context(), "request failed", "path", c.Request().URL.Path, "err", err)
	return tifa.Error{Status: 500, Message: "The service is unavailable. Please try again later."}
}
