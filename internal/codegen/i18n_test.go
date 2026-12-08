package codegen

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/liustack/tifa/internal/analyze"
)

// i18nManifest is a store in two languages next to a workbench without any.
func i18nManifest() *analyze.Manifest {
	both := []string{"zh-CN", "en-US"}
	return &analyze.Manifest{
		Module:  "example.com/x",
		SiteURL: "https://a.example.com",
		I18n: &analyze.I18n{Default: "zh-CN", Languages: both,
			Areas: []analyze.Area{{Dir: "app/store", Languages: both}}},
		Layouts: []analyze.Layout{
			{ID: "app/layout", Dir: "app", Path: "/", TSX: true, Routes: []string{"app/projects/route", "app/store/route"}},
			{ID: "app/store/layout", Dir: "app/store", Path: "/store", TSX: true, Parent: "app/layout", Area: "app/store", Languages: both, Routes: []string{"app/store/route"}},
		},
		Routes: []analyze.Route{
			{ID: "app/projects/route", Dir: "app/projects", Path: "/projects", Page: true, SSR: true, Memo: true, Layouts: []string{"app/layout"}},
			{ID: "app/store/route", Dir: "app/store", Path: "/store", Page: true, SSR: true, Memo: true, Layouts: []string{"app/layout", "app/store/layout"}, Area: "app/store", Languages: both},
		},
	}
}

func writeI18nApp(t *testing.T) string {
	root := t.TempDir()
	const component = "export default function X() { return null }\n"
	for _, f := range []string{"app/layout.tsx", "app/projects/page.tsx", "app/store/layout.tsx", "app/store/page.tsx"} {
		writeFile(t, filepath.Join(root, f), component)
	}
	return root
}

func TestAppGoCarriesTheLanguages(t *testing.T) {
	m := i18nManifest()
	files, err := Generate(writeI18nApp(t), m, false, fakeExports)
	if err != nil {
		t.Fatal(err)
	}
	app := strings.Join(strings.Fields(string(files["tifaapp/app.go"])), " ")
	for _, want := range []string{
		"I18n: &server.I18n{",
		`Default: "zh-CN"`,
		`Languages: []string{"zh-CN", "en-US"}`,
		`SiteURL: "https://a.example.com"`,
	} {
		if !strings.Contains(app, want) {
			t.Errorf("app.go lacks %s:\n%s", want, app)
		}
	}
	if strings.Count(app, `Languages: []string{"zh-CN", "en-US"},`) != 3 { // the site, the store Layout, the store route
		t.Errorf("app.go:\n%s", app)
	}
	// An app without languages writes none of it, and site.url alone.
	m.I18n = nil
	for i := range m.Layouts {
		m.Layouts[i].Area, m.Layouts[i].Languages = "", nil
	}
	for i := range m.Routes {
		m.Routes[i].Area, m.Routes[i].Languages = "", nil
	}
	files, err = Generate(writeI18nApp(t), m, false, fakeExports)
	if err != nil {
		t.Fatal(err)
	}
	if app := string(files["tifaapp/app.go"]); strings.Contains(app, "Languages") || strings.Contains(app, "I18n") || !strings.Contains(strings.Join(strings.Fields(app), " "), `SiteURL: "https://a.example.com"`) {
		t.Errorf("app.go of an app without languages:\n%s", app)
	}
}

// The routes of Go that a link can reach, those with a GET handler, are in the table by the paths of
// their area, grouped by its languages, with those outside every area in a group of no language. A
// route with other methods only is left out, unless it could answer the URL of a page. The built-in
// files of a site with site.url are there too, outside every area.
func TestLanguageTableHoldsTheGoRoutesOfAnArea(t *testing.T) {
	m := i18nManifest()
	both := []string{"zh-CN", "en-US"}
	get := []analyze.Handler{{Method: "GET"}}
	post := []analyze.Handler{{Method: "POST"}}
	layouts := []string{"app/layout", "app/store/layout"}
	m.Routes = append(m.Routes,
		analyze.Route{ID: "app/store/feed.xml/route", Dir: "app/store/feed.xml", Path: "/store/feed.xml", Handlers: get, SSR: true, Memo: true, Layouts: layouts, Area: "app/store", Languages: both},
		analyze.Route{ID: "app/store/items/id+/route", Dir: "app/store/items/id+", Path: "/store/items/{id}", Handlers: get, SSR: true, Memo: true, Layouts: layouts, Area: "app/store", Languages: both},
		analyze.Route{ID: "app/status/route", Dir: "app/status", Path: "/status", Handlers: get, SSR: true, Memo: true, Layouts: []string{"app/layout"}},
		// Only a POST: a webhook no link goes to.
		analyze.Route{ID: "app/store/hook/route", Dir: "app/store/hook", Path: "/store/hook", Handlers: post, SSR: true, Memo: true, Layouts: layouts, Area: "app/store", Languages: both},
		// Only a POST, but it answers the URL /store of the page too, as ServeMux picks it.
		analyze.Route{ID: "app/x+/route", Dir: "app/x+", Path: "/{x}", Handlers: post, SSR: true, Memo: true, Layouts: []string{"app/layout"}},
	)
	files, err := Generate(writeI18nApp(t), m, false, fakeExports)
	if err != nil {
		t.Fatal(err)
	}
	table := string(files["i18n.gen.ts"])
	want := "  go: [\n    [[\"zh-CN\", \"en-US\"], \"/store/feed.xml\", \"/store/items/{id}\"],\n    [[], \"/llms-full.txt\", \"/llms.txt\", \"/robots.txt\", \"/sitemap.xml\", \"/status\", \"/{x}\"],\n  ],\n"
	if !strings.Contains(table, want) {
		t.Errorf("i18n.gen.ts lacks %q:\n%s", want, table)
	}
	// Without site.url there are no built-in files, and an app that has a route at one of them keeps it.
	m.SiteURL = ""
	files, err = Generate(writeI18nApp(t), m, false, fakeExports)
	if err != nil {
		t.Fatal(err)
	}
	if table := string(files["i18n.gen.ts"]); strings.Contains(table, "sitemap.xml") {
		t.Errorf("i18n.gen.ts without site.url lists a built-in file:\n%s", table)
	}
	m.SiteURL = "https://a.example.com"
	m.Routes = append(m.Routes, analyze.Route{ID: "app/sitemap.xml/route", Dir: "app/sitemap.xml", Path: "/sitemap.xml", Handlers: get, SSR: true, Memo: true, Layouts: []string{"app/layout"}})
	files, err = Generate(writeI18nApp(t), m, false, fakeExports)
	if err != nil {
		t.Fatal(err)
	}
	if table := string(files["i18n.gen.ts"]); strings.Count(table, "/sitemap.xml") != 1 {
		t.Errorf("i18n.gen.ts lists /sitemap.xml twice:\n%s", table)
	}
}

func TestLanguageTableOfTheBrowser(t *testing.T) {
	files, err := Generate(writeI18nApp(t), i18nManifest(), false, fakeExports)
	if err != nil {
		t.Fatal(err)
	}
	want := tsHeader + `
// The languages of the app, from its _locales folders and tifa.yaml. routes lists the languages
// of the routes of the route tree that are in an area, by their TanStack route IDs: a Layout, a
// page, and the route that shows the 404 of a Layout. A route outside every area has none, is
// never prefixed, and is not here. areas holds, for the same routes, the number of segments of the
// path of the folder of their area, so the first that many segments of a path are the home of its
// area. go holds the paths of the routes of Go that have no page, in ServeMux syntax, each group
// after the languages of its area, none outside every area.
export const i18n: I18n | undefined = {
  default: "zh-CN",
  always: false,
  languages: ["zh-CN", "en-US"],
  routes: {
    "/_app/store": ["zh-CN", "en-US"],
    "/_app/store/": ["zh-CN", "en-US"],
  },
  areas: {
    "/_app/store": 1,
    "/_app/store/": 1,
  },
  go: [
    [[], "/llms-full.txt", "/llms.txt", "/robots.txt", "/sitemap.xml"],
  ],
}

export interface I18n {
  readonly default: string
  readonly always: boolean
  readonly languages: readonly string[]
  readonly routes: { readonly [routeId: string]: readonly string[] }
  readonly areas: { readonly [routeId: string]: number }
  // The routes of Go without a page: the languages of their area (none outside every area), then their paths in ServeMux syntax.
  readonly go: ReadonlyArray<readonly [readonly string[], ...string[]]>
}
`
	if got := string(files["i18n.gen.ts"]); got != want {
		t.Errorf("i18n.gen.ts =\n%s\nwant\n%s", got, want)
	}
	m := i18nManifest()
	m.I18n = nil
	files, err = Generate(writeI18nApp(t), m, false, fakeExports)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(files["i18n.gen.ts"]); !strings.Contains(got, "export const i18n: I18n | undefined = undefined") {
		t.Errorf("an app without languages:\n%s", got)
	}
}

func TestHandlerFunctionsOfAnAreaCallThePublicPath(t *testing.T) {
	m := i18nManifest()
	both := []string{"zh-CN", "en-US"}
	m.Routes = append(m.Routes,
		analyze.Route{ID: "app/store/mine/route", Dir: "app/store/mine", Path: "/store/mine", Handlers: []analyze.Handler{{Method: "POST"}}, Area: "app/store", Languages: both},
		analyze.Route{ID: "app/api/hook/route", Dir: "app/api/hook", Path: "/api/hook", Handlers: []analyze.Handler{{Method: "POST"}}},
	)
	files, err := Generate(writeI18nApp(t), m, false, fakeExports)
	if err != nil {
		t.Fatal(err)
	}
	mine := string(files["app/store/mine/route.gen.ts"])
	for _, want := range []string{`import { call, publicPath, type CallOptions } from "../../../runtime/call"`, "call(\"POST\", publicPath(`/store/mine`, [\"zh-CN\", \"en-US\"]), options"} {
		if !strings.Contains(mine, want) {
			t.Errorf("the handler of an area lacks %s:\n%s", want, mine)
		}
	}
	// A route outside every area is called as before.
	hook := string(files["app/api/hook/route.gen.ts"])
	if strings.Contains(hook, "publicPath") || !strings.Contains(hook, "call(\"POST\", `/api/hook`, options") {
		t.Errorf("the handler outside every area:\n%s", hook)
	}
}
