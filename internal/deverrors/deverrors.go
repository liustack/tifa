// Package deverrors holds the errors tifa dev keeps for `tifa errors`: their kinds, their JSON
// form, and the lists that keep the latest of each kind and count repeats. The app under
// server.DevMain keeps its request errors and render warnings with them, and tifa dev the errors
// of the browser.
package deverrors

import (
	"slices"
	"strconv"
	"sync"
)

// Path is where tifa dev answers `tifa errors` (GET) and takes the errors pages report (POST), and
// where the app under server.DevMain answers tifa dev with its own (GET) and forgets them (DELETE).
// tifa dev never forwards a browser request under /__tifa/dev/ to the app.
const Path = "/__tifa/dev/errors"

// PagesPath is where tifa dev takes the address of each page that loaded in a browser (POST), so
// that `tifa errors` can say whether a browser ran the pages since the last build.
const PagesPath = "/__tifa/dev/pages"

// PageReport is what a page sends to PagesPath once it loaded.
type PageReport struct {
	URL string `json:"url"`
}

// StatusPath is where tifa dev answers `tifa dev status` and `tifa dev --background` (GET) with its
// Status at once, also during a build. Its answers carry PIDHeader.
const StatusPath = "/__tifa/dev/status"

// PIDHeader is the header in which tifa dev names its process ID when it answers at Path, so that
// `tifa errors` knows the answer comes from the tifa dev that .tifa/dev.lock names.
const PIDHeader = "X-Tifa-Dev-Pid"

// Build states of tifa dev, as Status gives them.
const (
	Starting = "starting" // the first build has not ended
	Building = "building" // a later build runs
	OK       = "ok"       // the last build worked and the app runs
	Failed   = "failed"   // the last build failed or the app does not run, see Status.Failure
)

// Status is what tifa dev answers at StatusPath: the state of its builds. Failure is set when State
// is Failed.
type Status struct {
	State   string   `json:"state"`
	Failure *Failure `json:"failure,omitempty"`
	// AppPID is the process ID of the app that runs now, 0 while none does. A debugger attaches to it.
	AppPID int `json:"appPid,omitempty"`
}

// Max is how many different errors each list keeps, as the panel of the page does.
const Max = 20

// Failure is what the overlay of every page shows: a build that failed, an app that did not start,
// stopped or did not load the new server render.
type Failure struct {
	Title string `json:"title"`
	Error string `json:"error"`
	// Doc is the doc section that explains this kind of error, see Report.WithDocs.
	Doc string `json:"doc"`
}

// FailureOf returns the failure with title and its error, and the doc section of its kind.
func FailureOf(title, err string) *Failure {
	doc := docBuild
	switch title {
	case "The app did not load the content":
		doc = docContent
	case "Build failed", "The app did not start", "The app stopped", "The app did not load the new server render":
	default:
		doc = ""
	}
	return &Failure{Title: title, Error: err, Doc: doc}
}

// The doc sections that explain each kind of error, in the docs of the Tifa version the app uses:
// the paths are relative to the folder of the module, which `go tool tifa docs` prints. Only kinds
// with a section of their own have one. TestEveryDocLinkPointsToASectionThatExists checks each.
const (
	docBuild   = "docs/build-and-deploy/dev-errors.md#when-a-build-fails"
	docContent = "docs/pages-and-data/content.md#tifa-dev"
	docRequest = "docs/pages-and-data/errors.md#what-an-error-you-return-becomes"
	docBrowser = "docs/build-and-deploy/dev-errors.md#errors-in-the-browser"
	docCSP     = "docs/build-and-deploy/headers-and-origins.md#content-security-policy"
	docRenders = "docs/build-and-deploy/dev-errors.md#log"
)

// Request is an unexpected error of a request, which went to OnError: the request, the status
// and the public message it got, and the error with its stack trace in the source files.
type Request struct {
	Method  string `json:"method"`
	URL     string `json:"url"`
	Status  int    `json:"status"`
	Message string `json:"message"`
	Error   string `json:"error"`
	Count   int    `json:"count"`
	Doc     string `json:"doc"`
}

// Render is a page whose two renders of the same data differed.
type Render struct {
	Method string `json:"method"`
	URL    string `json:"url"`
	Text   string `json:"text"`
	Count  int    `json:"count"`
	Doc    string `json:"doc"`
}

// Visit is a path tifa dev asked for before it read the errors, as `tifa errors --visit` wants:
// the path with its query, the status of the answer, and Error when no answer came. Redirects are
// not followed.
type Visit struct {
	Path   string `json:"path"`
	Status int    `json:"status"`
	Error  string `json:"error"`
}

// Failed reports whether the visit got no answer or a status of 500 or more.
func (v Visit) Failed() bool { return v.Error != "" || v.Status >= 500 }

// Browser is an error of the browser as the panel of the page shows it. Kind is "recoverable"
// (a hydration mismatch or another error React recovered from, Title says which), "uncaught" or
// "rejection", or "csp" for something the Content-Security-Policy blocked (Title tells an
// enforced policy from a report-only one). URL is the page that reported it first.
type Browser struct {
	Kind  string `json:"kind"`
	Title string `json:"title"`
	URL   string `json:"url"`
	Text  string `json:"text"`
	Count int    `json:"count"`
	Doc   string `json:"doc"`
}

// BrowserReport is what a page sends for each error it shows. Message and Stack make the key, as
// in the panel. Text is what the panel shows.
type BrowserReport struct {
	Kind    string `json:"kind"`
	Title   string `json:"title"`
	Message string `json:"message"`
	Stack   string `json:"stack"`
	Text    string `json:"text"`
	URL     string `json:"url"`
}

// App is what the app under server.DevMain answers at Path.
type App struct {
	Requests []Request `json:"requests"`
	Renders  []Render  `json:"renders"`
}

// Report is what tifa dev answers at Path: the errors since the last build started. Failure is
// nil when everything builds and runs.
type Report struct {
	Failure  *Failure  `json:"failure"`
	Requests []Request `json:"requests"`
	Browser  []Browser `json:"browser"`
	Renders  []Render  `json:"renders"`
	// Visits are the paths tifa dev asked for before it read the errors, in the order given.
	Visits []Visit `json:"visits"`
	// HasPages is false for an app without pages, which no browser loads.
	HasPages bool `json:"hasPages"`
	// BrowserPages are the addresses of the pages that loaded in a browser since the last build
	// started, oldest first. Errors of the browser come only from them.
	BrowserPages []string `json:"browserPages"`
	// Warnings are the warnings of the last build, such as those of the analysis, the idiom checks
	// and the content. They are not errors: Empty ignores them.
	Warnings []string `json:"warnings"`
}

// Empty reports whether r has no error (warnings are not errors). A visit that failed is one.
func (r Report) Empty() bool {
	return r.Failure == nil && len(r.Requests) == 0 && len(r.Browser) == 0 && len(r.Renders) == 0 &&
		!slices.ContainsFunc(r.Visits, Visit.Failed)
}

// WithDocs returns r with the doc section of each request error, browser error and render that
// differed. The lists of r are changed in place.
func (r Report) WithDocs() Report {
	for i := range r.Requests {
		r.Requests[i].Doc = docRequest
	}
	for i := range r.Browser {
		r.Browser[i].Doc = docBrowser
		if r.Browser[i].Kind == "csp" {
			r.Browser[i].Doc = docCSP
		}
	}
	for i := range r.Renders {
		r.Renders[i].Doc = docRenders
	}
	return r
}

// Normal returns r with empty lists in place of nil ones, so that its JSON has [] for them.
func (r Report) Normal() Report {
	r.Requests = orEmpty(r.Requests)
	r.Browser = orEmpty(r.Browser)
	r.Renders = orEmpty(r.Renders)
	r.Visits = orEmpty(r.Visits)
	r.BrowserPages = orEmpty(r.BrowserPages)
	r.Warnings = orEmpty(r.Warnings)
	return r
}

func orEmpty[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// Requests keeps the latest request errors. The same request, status and error counts up. The
// zero value is empty and ready to use, and it is safe for concurrent use.
type Requests struct{ recent[Request] }

func (r *Requests) Add(e Request) {
	r.add(e.Method+"\n"+e.URL+"\n"+strconv.Itoa(e.Status)+"\n"+e.Error, e)
}

// Renders keeps the latest pages whose renders differed, by request: the text names the values
// that differed, which change from one render to the next.
type Renders struct{ recent[Render] }

func (r *Renders) Add(e Render) { r.add(e.Method+"\n"+e.URL, e) }

// BrowserErrors keeps the latest errors of the browser, by kind, message and stack.
type BrowserErrors struct{ recent[Browser] }

func (r *BrowserErrors) Add(e BrowserReport) {
	r.add(e.Kind+"\n"+e.Message+"\n"+e.Stack, Browser{Kind: e.Kind, Title: e.Title, URL: e.URL, Text: e.Text})
}

// Pages keeps the addresses of the last Max different pages that loaded in a browser. The zero
// value is empty and ready to use, and it is safe for concurrent use.
type Pages struct {
	mu   sync.Mutex
	urls []string
}

// Add records that the page at url loaded. A page that loads again moves to the end.
func (p *Pages) Add(url string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.urls = append(slices.DeleteFunc(p.urls, func(u string) bool { return u == url }), url)
	if len(p.urls) > Max {
		p.urls = slices.Delete(p.urls, 0, len(p.urls)-Max)
	}
}

// List returns the addresses, oldest first, never nil.
func (p *Pages) List() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string{}, p.urls...)
}

// Clear forgets every page.
func (p *Pages) Clear() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.urls = nil
}

type counted[T any] interface{ withCount(int) T }

func (e Request) withCount(n int) Request { e.Count = n; return e }
func (e Render) withCount(n int) Render   { e.Count = n; return e }
func (e Browser) withCount(n int) Browser { e.Count = n; return e }

// recent keeps the first entry of the last Max keys, oldest first, with the number of times each
// key was added since.
type recent[T counted[T]] struct {
	mu      sync.Mutex
	entries []entry[T]
}

type entry[T any] struct {
	key string
	v   T
	n   int
}

func (r *recent[T]) add(key string, v T) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.entries {
		if r.entries[i].key == key {
			r.entries[i].n++
			return
		}
	}
	r.entries = append(r.entries, entry[T]{key: key, v: v, n: 1})
	if len(r.entries) > Max {
		r.entries = slices.Delete(r.entries, 0, len(r.entries)-Max)
	}
}

// List returns the entries, oldest first, never nil.
func (r *recent[T]) List() []T {
	r.mu.Lock()
	defer r.mu.Unlock()
	list := make([]T, len(r.entries))
	for i, e := range r.entries {
		list[i] = e.v.withCount(e.n)
	}
	return list
}

// Clear forgets every entry.
func (r *recent[T]) Clear() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.entries = nil
}
