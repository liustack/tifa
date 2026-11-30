package tifa

import (
	"context"
	"net/http"
	"time"

	"github.com/liustack/tifa/internal/core"
)

// Ctx is one request and its response. Load, Layout, the method handlers, Validate, OnRequest and
// OnError receive it.
//
// It is a type of its own, not an alias of the type that holds the request inside Tifa, so that
// go doc and pkg.go.dev show its methods: they show none for an alias.
type Ctx core.Ctx

func (c *Ctx) core() *core.Ctx { return (*core.Ctx)(c) }

// Bind decodes the request body into v by Content-Type: JSON, URL-encoded form or multipart form.
// A multipart form also fills the fields of type *multipart.FileHeader and []*multipart.FileHeader
// with its files. Client mistakes come back as Error with status 400, 408, 413 or 415. A method
// handler with an input gets it decoded this way, so call Bind only in a handler that takes the
// Ctx alone. It fails the build in a Load or a Layout.
func (c *Ctx) Bind(v any) error { return core.Public[Error](c.core().Bind(v)) }

// BindQuery decodes the query string into the struct v, with the names and value types of a
// form body. Query parameters that name no field are ignored. A query string that does not parse,
// or a value that does not, comes back as Error with status 400. Every exported field of v must be
// one a form fills, or BindQuery returns an error whatever the query holds. It is for method
// handlers: a Load or a Layout takes its query parameters as a second parameter, and calling
// BindQuery there fails the build.
func (c *Ctx) BindQuery(v any) error { return core.Public[Error](c.core().BindQuery(v)) }

// Context returns the context of the request, which is canceled when the client goes away or the
// request ends. Pass it to the database and to outgoing requests, so they stop when nobody
// waits for the answer. WithContext gives a Ctx that carries another one.
func (c *Ctx) Context() context.Context { return c.core().Context() }

// WithContext returns a shallow copy of c whose request carries ctx, as http.Request.WithContext does.
// c is not changed. Both share the response and the state of the request: Loads run once for either,
// and the multipart files of the copy are removed when the request ends.
func (c *Ctx) WithContext(ctx context.Context) *Ctx { return (*Ctx)(c.core().WithContext(ctx)) }

// Param returns the value of the path parameter name, decoded, such as c.Param("order") for the
// folder order+. In a Layout function it is "" for a parameter of a folder below the Layout, as in
// the copy Request returns there.
func (c *Ctx) Param(name string) string { return c.core().Param(name) }

// Query returns the first value of the query parameter name, "" when there is none, from the
// request Request returns. It is for method handlers, Validate and OnRequest: a Load or a Layout
// takes its query parameters as a second parameter, and calling Query there fails the build.
func (c *Ctx) Query(name string) string { return c.core().Query(name) }

// QueryValues returns every value of the query parameter name, in order, and nil when there is
// none. Query returns only the first. Like Query, it fails the build in a Load or a Layout.
func (c *Ctx) QueryValues(name string) []string { return c.core().QueryValues(name) }

// Header returns the first value of the request header name, "" when the request has none. The
// name is not case-sensitive. A GET of a page with Cache in its route.go is anonymous, and the app
// sees none of the headers that tell visitors apart.
func (c *Ctx) Header(name string) string { return c.core().Header(name) }

// Cookie returns the request cookie name, and http.ErrNoCookie when the request has none. A GET
// of a page with Cache in its route.go is anonymous and has no cookies.
func (c *Ctx) Cookie(name string) (*http.Cookie, error) { return c.core().Cookie(name) }

// Pattern is the path of the matched route, such as "/projects/{project}", empty when the URL
// matched no route.
func (c *Ctx) Pattern() string { return c.core().Pattern() }

// Path is the path of the page as the visitor sees it in the address bar: escaped the way the
// browser writes it, with the language prefix and without the query. The page load and the data
// request of a client navigation give the same path, and a handler gets its own path. Calling it
// in a Layout fails the build: a Layout is shared by the pages below it.
func (c *Ctx) Path() string { return c.core().Path() }

// IsDataRequest reports whether this is the data request of a navigation in the browser router,
// rather than a page load.
func (c *Ctx) IsDataRequest() bool { return c.core().IsDataRequest() }

// Language returns the language of the route the request is for: the language in the URL, the
// default language when the URL has none, and so for a route outside every area of a site with
// languages. It is empty on a site without languages.
func (c *Ctx) Language() string { return c.core().Language() }

// Alternate is one version of a page in a language, see Ctx.SetAlternates. Path is the URL
// path of that version as a visitor sees it, escaped, with no query and no language prefix: tifa
// adds the prefix of the language.
type Alternate struct {
	Language string
	Path     string
}

// SetAlternates replaces the versions of the page in other languages. Without it a page exists in
// every language of its area, at the same path under another prefix. Call it in a Load of a page
// where that is wrong: a content entry whose slug differs in another language, or that is missing
// in one. Include the page itself. The last call wins, and an empty list says the page has one
// version.
func (c *Ctx) SetAlternates(list []Alternate) {
	kept := make([]core.Alternate, len(list))
	for i, a := range list {
		kept[i] = core.Alternate(a)
	}
	c.core().SetAlternates(kept)
}

// SetBodyLimit changes the request body limit, server.body_limit by default. Call it before
// anything reads the body, on the goroutine that handles the request, usually in OnRequest. Once
// reading has started it returns an error and the limit stays as it was.
func (c *Ctx) SetBodyLimit(n int64) error { return c.core().SetBodyLimit(n) }

// SetReadTimeout gives the body of this request d to arrive, in place of server.read_timeout, and
// the answer server.write_timeout after that. Call it before anything reads the body, on the
// goroutine that handles the request, usually in OnRequest. Once reading has started it returns an
// error and the deadline stays as it was. It also returns an error when d is not over 0 or when the
// response cannot reach the connection, such as behind a middleware of SetHTTPHandler that does
// not unwrap it. A request with no body, such as a GET, keeps its deadlines and the call does
// nothing. A Ctx a test made with tifatest.NewCtx has no connection, and the call does nothing
// either.
func (c *Ctx) SetReadTimeout(d time.Duration) error { return c.core().SetReadTimeout(d) }

// SetHeader sets the response header key to value, replacing any value it had. It may be called
// in a Load or a Layout too, also from Loads that run at once: the page sends the header with
// its answer.
func (c *Ctx) SetHeader(key, value string) { c.core().SetHeader(key, value) }

// SetCookie adds a Set-Cookie header for cookie to the response. It may be called in a Load or a
// Layout too. The cookie goes out as written: set HttpOnly, Secure and SameSite yourself.
func (c *Ctx) SetCookie(cookie *http.Cookie) { c.core().SetCookie(cookie) }

// JSON writes v as the JSON answer with status code, and Content-Type application/json. Map keys
// are sorted, a nil slice is [] and a nil map is {}. A method handler that returns a value needs
// no call: Tifa writes the value. It fails the build in a Load or a Layout, and returns an
// error there without writing, since the page writes the answer.
func (c *Ctx) JSON(code int, v any) error { return c.core().JSON(code, v) }

// Text writes s as the answer with status code, and Content-Type text/plain in UTF-8. Like JSON,
// it is not for a Load or a Layout.
func (c *Ctx) Text(code int, s string) error { return c.core().Text(code, s) }

// NoContent writes status code with no body, such as http.StatusNoContent after a write that
// returns nothing. Like JSON, it is not for a Load or a Layout.
func (c *Ctx) NoContent(code int) error { return c.core().NoContent(code) }

// Request returns the request. In a Load or Layout function, and the functions it calls, it is a
// copy made on the first call of the run, which holds what the function may depend on: the query
// parameters it declared, the path parameters of its own folder for a Layout, and no body. Each
// run has its own copy, so a function that changes it changes nothing of another.
func (c *Ctx) Request() *http.Request { return c.core().Request() }

// Writer returns the http.ResponseWriter of the request, for an answer JSON, Text and NoContent do
// not write, such as a file, a stream or server-sent events. Write the headers first, then the
// body. Writing to it from a Load or a Layout breaks the page, which Tifa writes once they return.
func (c *Ctx) Writer() http.ResponseWriter { return c.core().Writer() }
