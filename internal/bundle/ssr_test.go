package bundle

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/liustack/beastjs"
	beastjstifa "github.com/liustack/beastjs/tifa"

	"github.com/liustack/tifa/internal/config"
	"github.com/liustack/tifa/internal/ssr"
	"github.com/liustack/tifa/js"
)

// buildScript builds entry of root like an SSR bundle with the tifa plugin and fails the test on
// an error.
func buildScript(t *testing.T, root, entry string) (string, []string) {
	t.Helper()
	code, modules, err := script(testdata(t), root, entry, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	return code, modules
}

// buildPrinting builds entry of root like buildScript and returns the code and what the build
// printed, its warnings among it.
func buildPrinting(t *testing.T, root, entry string) (string, string) {
	t.Helper()
	var output strings.Builder
	code, _, err := script(testdata(t), root, entry, &output)
	if err != nil {
		t.Fatal(err)
	}
	requireMarked(t, output.String())
	return code, output.String()
}

// notRecognized starts every build warning that says a rewrite of the plugin did not recognize the
// code it was to change. internal/bundle, test/e2e and the scheduled CI job look for this text.
const notRecognized = "tifa rewrite not recognized: "

// requireMarked fails the test when a warning of a build that says "the tifa plugin" does not
// know, cannot or does not do something does not start with notRecognized, which every such
// warning must so that one text finds them all. The warning about $$FORM_ACTION says what a module
// has and not what the plugin failed to read, and is the one that has no mark.
func requireMarked(t *testing.T, printed string) {
	t.Helper()
	for _, warning := range strings.Split(printed, "[plugin ")[1:] {
		_, text, _ := strings.Cut(warning, "] ")
		if strings.Contains(text, "the tifa plugin") && !strings.Contains(text, "$$FORM_ACTION") && !strings.HasPrefix(text, notRecognized) {
			t.Errorf("a warning that the plugin did not recognize its code does not start with %q:\n%s", notRecognized, text)
		}
	}
}

func hasModule(modules []string, suffix string) bool {
	return slices.ContainsFunc(modules, func(m string) bool { return strings.HasSuffix(m, suffix) })
}

func TestSSRTrimmedReactRendersOnlyTheStringRenderer(t *testing.T) {
	root := copyTestdata(t, "ssr", true)
	code, modules := buildScript(t, root, "render.tsx")
	if hasModule(modules, "react-dom-server.edge.production.js") {
		t.Error("the stream renderer is bundled")
	}
	if !hasModule(modules, "react-dom-server-legacy.browser.production.js") {
		t.Errorf("the string renderer is missing: %v", modules)
	}
	html := evalResult(t, code)
	if !strings.Contains(html, "&lt;script&gt;订单 &amp; 🙂&lt;/script&gt;") {
		t.Errorf("text not escaped: %s", html)
	}
	if !strings.Contains(html, "<!--$-->") {
		t.Errorf("Suspense boundary marker missing: %s", html)
	}
}

// renderToString leaves a Suspense boundary whose content threw to the browser and tells no one
// of the error. The tifa plugin gives it the onError option of React's other renderers, so the
// server can report the error.
func TestSSRReportsTheErrorAComponentThrowsInsideSuspense(t *testing.T) {
	root := copyTestdata(t, "ssr", true)
	writeTree(t, root, map[string]string{"throws.tsx": "import './host'\n" +
		"import { renderToString } from 'react-dom/server.edge'\nimport { Suspense } from 'react'\n" +
		"const errors: unknown[] = []\n" +
		"function Broken(): never {\n  throw new Error('BROKEN')\n}\n" +
		"const html = renderToString(<Suspense fallback=\"loading\"><Broken /></Suspense>, { onError: (e: unknown) => errors.push(e) } as any)\n" +
		"globalThis.result = html + ' ' + errors.map((e) => (e as Error).message).join()\n",
	})
	code, _ := buildScript(t, root, "throws.tsx")
	if got := evalResult(t, code); !strings.HasPrefix(got, "<!--$!-->") || !strings.HasSuffix(got, " BROKEN") {
		t.Errorf("result = %q, want the boundary left to the browser and the error", got)
	}
}

// The runtime finds a boundary React left to the browser in the HTML, not in the errors onError
// got: a component that throws, suspends or is a lazy component that has not loaded reports to
// onError, but one that asks for the browser with use(browser()) reports only to the
// onBrowserBailout option, which renderToString does not take. The page still needs the marker.
func TestSSRLeavesABoundaryToTheBrowserWithOrWithoutAnError(t *testing.T) {
	root := copyTestdata(t, "ssr", true)
	writeTree(t, root, map[string]string{"left.tsx": "import './host'\n" +
		"import { renderToString } from 'react-dom/server.edge'\nimport { browser } from 'react-dom'\n" +
		"import { Suspense, lazy, use, type ReactNode } from 'react'\n" +
		"function Throws(): never { throw new Error('THROWS') }\n" +
		"function Suspends(): never { throw new Promise(() => {}) }\n" +
		"const Lazy = lazy(() => new Promise<never>(() => {}))\n" +
		"function Browser() { use((browser as any)('BROWSER')); return null }\n" +
		"const cases: [string, ReactNode][] = [['throws', <Throws />], ['suspends', <Suspends />], ['lazy', <Lazy />], ['browser', <Browser />]]\n" +
		"globalThis.result = cases.map(([name, node]) => {\n" +
		"  const errors: unknown[] = []\n" +
		"  const html = renderToString(<p><Suspense fallback=\"wait\">{node}</Suspense></p>, { onError: (e: unknown) => errors.push(e) } as any)\n" +
		"  return name + ' ' + html.includes('<!--$!-->') + ' ' + errors.length\n" +
		"}).join(', ')\n",
	})
	code, _ := buildScript(t, root, "left.tsx")
	if got, want := evalResult(t, code), "throws true 1, suspends true 1, lazy true 1, browser true 0"; got != want {
		t.Errorf("result = %q, want %q", got, want)
	}
}

// A render inside a render reports its errors to its own onError, and to no one without one, as
// React's other renderers do. The outer render gets only its own.
func TestSSRReportsTheErrorsOfEachRenderToItsOwnOnError(t *testing.T) {
	root := copyTestdata(t, "ssr", true)
	writeTree(t, root, map[string]string{"nested.tsx": "import './host'\n" +
		"import { renderToString, renderToStaticMarkup } from 'react-dom/server.edge'\nimport { Suspense } from 'react'\n" +
		"const outer: Error[] = [], inner: Error[] = []\n" +
		"function Inner(): never { throw new Error('INNER') }\n" +
		"function Outer(): never {\n" +
		"  renderToString(<Suspense fallback=\"a\"><Inner /></Suspense>)\n" +
		"  renderToStaticMarkup(<Suspense fallback=\"b\"><Inner /></Suspense>, { onError: (e: Error) => inner.push(e) } as any)\n" +
		"  throw new Error('OUTER')\n}\n" +
		"renderToString(<Suspense fallback=\"c\"><Outer /></Suspense>, { onError: (e: Error) => outer.push(e) } as any)\n" +
		"renderToString(<Suspense fallback=\"d\"><Inner /></Suspense>)\n" +
		"globalThis.result = [outer, inner].map((l) => l.map((e) => e.message).join()).join(' ')\n",
	})
	code, _ := buildScript(t, root, "nested.tsx")
	if got := evalResult(t, code); got != "OUTER INNER" {
		t.Errorf("result = %q, want OUTER INNER", got)
	}
}

// escapes.tsx renders, three times over, texts and attribute values that need escaping and some
// that do not: every character React escapes, text that is not ASCII and a lone surrogate, values
// that are not strings, among them an object whose text changes on every call, and long texts.
const escapesPage = "import './host'\n" +
	"import { renderToString } from 'react-dom/server.edge'\n" +
	"const texts = ['plain', '', '&', '<>', `\"'`, 'a & b < c > d \" e \\' f', '订单 & 🙂', '\\ud800 & lone', 'x'.repeat(5000) + '&']\n" +
	"for (let i = 0; i < 16; i++) texts.push(`${i} &`.padEnd(4096, '<'))\n" +
	"texts.push('a&'.repeat(70000))\n" +
	"let calls = 0\n" +
	"const changing = { toString: () => `call ${calls++} & <` }\n" +
	"const values = [0, -0, 1.5, 10n, true, false, null, changing, ...texts.slice(0, 9)]\n" +
	"function Page() {\n" +
	"  return <div>\n" +
	"    {texts.map((t, i) => <p key={i} className={t}>{t}</p>)}\n" +
	"    {values.map((v, i) => <i key={i} title={v as any} data-v={v as any}>{typeof v === 'object' ? String(v) : (v as any)}</i>)}\n" +
	"  </div>\n" +
	"}\n" +
	"globalThis.result = [0, 1, 2].map(() => renderToString(<Page />)).join('\\n')\n"

// engineEscape makes a VM give a bundle the escape of the engine as the pool of internal/ssr does,
// under the name __tifa_escape, and count its calls in globalThis.escapeCalls.
func engineEscape(t *testing.T) func(*beastjs.VM) {
	return func(vm *beastjs.VM) {
		t.Helper()
		if err := beastjstifa.RegisterHook(vm, "__tifa_escape"); err != nil {
			t.Fatal(err)
		}
		if _, err := vm.Eval(context.Background(), "globalThis.__engine_escape = __tifa_escape, globalThis.escapeCalls = 0\n"+
			"globalThis.__tifa_escape = (text) => (globalThis.escapeCalls++, __engine_escape(text))"); err != nil {
			t.Fatal(err)
		}
	}
}

// The tifa plugin makes the escape of React's string renderer the __tifa_escape of the VM when the
// VM has one. Pages render the same HTML with it, without it (then React's own function escapes)
// and in a React DOM the plugin cannot change, which the build warns of.
func TestSSRAsksTheEngineToEscape(t *testing.T) {
	root := copyTestdata(t, "ssr", true)
	unknown := withReactDOM(t, "function escapeTextForBrowser(text) {", "function escapeTextForBrowser(text) /* changed */ {")
	for name, page := range map[string]string{"escapes": escapesPage, "every unit": everyEscapePage} {
		writeTree(t, root, map[string]string{"escapes.tsx": page})
		code, printed := buildPrinting(t, root, "escapes.tsx")
		if strings.Contains(printed, "escape") {
			t.Errorf("%s: the build prints:\n%s", name, printed)
		}
		writeTree(t, unknown, map[string]string{"escapes.tsx": page})
		unchanged, unknownPrinted := buildPrinting(t, unknown, "escapes.tsx")
		if !strings.Contains(unknownPrinted, installedReact(t, "react-dom")+": ") || !strings.Contains(unknownPrinted, "the tifa plugin does not ask the engine to escape") {
			t.Errorf("%s: the build of a React DOM it does not know prints:\n%s", name, unknownPrinted)
		}
		want := evalResult(t, unchanged)
		if got := evalResult(t, code); got != want {
			t.Errorf("%s: the page renders otherwise without __tifa_escape", name)
		}
		if got := evalResultWith(t, code, engineEscape(t)); got != want {
			t.Errorf("%s: the page renders otherwise with __tifa_escape", name)
		}
		calls := evalResultWith(t, code+"\nglobalThis.result = String(globalThis.escapeCalls)", engineEscape(t))
		if n, err := strconv.Atoi(calls); err != nil || n < 100 {
			t.Errorf("%s: React DOM called __tifa_escape %q times", name, calls)
		}
	}
}

// React's string renderer that calls escapeTextForBrowser before the module defines it keeps the
// function it has and does not ask the engine, which would leave the call without a function.
func TestSSRDoesNotAskTheEngineWhereTheEscapeIsCalledEarly(t *testing.T) {
	changed := withReactDOM(t, "function getIteratorFn(maybeIterable) {", "var tifaEarly = escapeTextForBrowser(\"<\");\nfunction getIteratorFn(maybeIterable) {")
	writeTree(t, changed, map[string]string{"escapes.tsx": escapesPage})
	code, printed := buildPrinting(t, changed, "escapes.tsx")
	if !strings.Contains(printed, installedReact(t, "react-dom")+": ") || !strings.Contains(printed, "the tifa plugin does not ask the engine to escape") {
		t.Errorf("the build prints:\n%s", printed)
	}
	if strings.Contains(code, "__tifa_escape") {
		t.Error("the bundle asks for __tifa_escape")
	}
}

// attributesPage renders every attribute that pushAttribute of React DOM writes through
// pushStringAttribute or past isAttributeNameSafe, and others beside them, with values of every
// kind: strings with characters to escape, numbers, booleans, null, undefined, a symbol, functions,
// an object with its own text and a bigint. A render that throws gives its message. The names of the
// SVG attributes go on an svg element.
const attributesPage = "import './host'\n" +
	"import { renderToString } from 'react-dom/server.edge'\n" +
	"const names = ['className', 'tabIndex', 'dir', 'role', 'viewBox', 'width', 'height', 'xlinkHref', 'xlinkActuate', 'xlinkArcrole', 'xlinkRole',\n" +
	"  'xlinkShow', 'xlinkTitle', 'xlinkType', 'xmlBase', 'xmlLang', 'xmlSpace', 'data-x', 'aria-x', 'htmlFor', 'acceptCharset', 'strokeWidth',\n" +
	"  'foo', 'x:y', 'bad name', '9lives', 'onClick', 'style', 'value', 'href', 'src', 'hidden', 'span', 'download',\n" +
	"  'action', 'formAction', 'id', 'alt', 'rowSpan', 'cols', 'capture', 'contentEditable', 'constructor', 'toString', '__proto__', 'hasOwnProperty']\n" +
	"const values: unknown[] = ['text', '', 'a & b < \"c\" d\\'e', 0, 5, -1.5, NaN, true, false, null, undefined, Symbol('s'), () => 1,\n" +
	"  { toString: () => 'obj<' }, 10n, '\\ud800 lone']\n" +
	"const out: string[] = []\n" +
	"for (const name of names) {\n" +
	"  for (const value of values) {\n" +
	"    const props = { [name]: value } as any\n" +
	"    try {\n" +
	"      out.push(renderToString(<div><svg {...props}><use {...props} /></svg><p {...props} /></div>))\n" +
	"    } catch (e) {\n" +
	"      out.push(name + ' ' + String(typeof value) + ' threw ' + (e as Error).message)\n" +
	"    }\n" +
	"  }\n" +
	"}\n" +
	"globalThis.result = out.join('\\n')\n"

// literalPush finds the push of an attribute whose name is a string, written as one chunk with the
// name, in a minified bundle.
var literalPush = regexp.MustCompile("\\w+\\.push\\(` class=\"`,\\w+\\(\\w+\\),`\"`\\)")

// pushAttribute writes className as one chunk and a call of escapeTextForBrowser, without calling
// pushStringAttribute, and the tifa plugin checks the names of attributes without calling
// isAttributeNameSafe when it has seen them. Pages render the same as in a React DOM the plugin does
// not change.
func TestSSRWritesAttributesWithFewerCalls(t *testing.T) {
	root := copyTestdata(t, "ssr", true)
	writeTree(t, root, map[string]string{"attributes.tsx": attributesPage})
	code, printed := buildPrinting(t, root, "attributes.tsx")
	if !literalPush.MatchString(code) {
		t.Error("the bundle writes className through pushStringAttribute")
	}
	if strings.Contains(printed, "pushStringAttribute") {
		t.Errorf("the build prints:\n%s", printed)
	}
	written := evalResult(t, code)
	for _, want := range []string{"<p class=\"text\">", "<p class=\"a &amp; b &lt; &quot;c&quot; d&#x27;e\">", "<p tabindex=\"5\">", "<svg viewBox=\"text\">", "<p width=\"0\">", "xlink:href=\"text\"", "xml:lang=\"text\"", "<p data-x=\"true\">", "<p aria-x=\"false\">", "<p foo=\"obj&lt;\">"} {
		if !strings.Contains(written, want) {
			t.Errorf("the page has no %s", want)
		}
	}
	for name, change := range map[string][2]string{
		"pushStringAttribute": {"function pushStringAttribute(target, name, value) {", "function pushStringAttribute(target, name, value) /* changed */ {"},
		"isAttributeNameSafe": {"function isAttributeNameSafe(attributeName) {", "function isAttributeNameSafe(attributeName) /* changed */ {"},
		"the default branch":  {"if (((name = aliases.get(name) || name), isAttributeNameSafe(name))) {", "if (((name = aliases.get(name) || name), isAttributeNameSafe(name) /* changed */)) {"},
		"the url cases":       {"null == value ||\n        \"function\" === typeof value ||", "null == value || /* changed */\n        \"function\" === typeof value ||"},
		"the xlinkHref case":  {"case \"xlinkHref\":", "case \"xlinkHref\": /* changed */"},
		"the type switch":     {"switch (typeof value) {\n            case \"function\":", "switch (typeof value /* changed */) {\n            case \"function\":"},
	} {
		changed := withReactDOM(t, change[0], change[1])
		writeTree(t, changed, map[string]string{"attributes.tsx": attributesPage})
		code, printed := buildPrinting(t, changed, "attributes.tsx")
		if literalPush.MatchString(code) {
			t.Errorf("%s: the bundle writes className in one chunk of a React DOM it does not know", name)
		}
		if !strings.Contains(printed, installedReact(t, "react-dom")+": ") || !strings.Contains(printed, "the tifa plugin does not write the common attributes") {
			t.Errorf("%s: the build prints:\n%s", name, printed)
		}
		if got := evalResult(t, code); got != written {
			t.Errorf("%s: the page renders otherwise without the change", name)
		}
	}
}

// everyEscapePage renders, as text and as attribute values, every UTF-16 code unit between two
// ampersands, all of them in a row, and 3,000 strings of up to 40 code units drawn from the
// characters React escapes, letters, lone surrogates and characters outside Latin-1.
const everyEscapePage = "import './host'\n" +
	"import { renderToString } from 'react-dom/server.edge'\n" +
	"const units = Array.from({ length: 0x10000 }, (_, c) => String.fromCharCode(c))\n" +
	"const texts = [units.join('&'), units.join(''), units.join('<a>')]\n" +
	"const alphabet = ['a', 'b', ' ', '&', '<', '>', '\"', \"'\", '&amp;', '\\ud800', '\\udc00', 'é', '订', '🙂']\n" +
	"let seed = 1\n" +
	"const random = (n: number) => ((seed = (seed * 1103515245 + 12345) % 2147483648), seed % n)\n" +
	"for (let i = 0; i < 3000; i++) {\n" +
	"  let s = ''\n" +
	"  for (let n = random(41); n > 0; n--) s += alphabet[random(alphabet.length)]\n" +
	"  texts.push(s)\n" +
	"}\n" +
	"globalThis.result = renderToString(<div>{texts.map((t, i) => <p key={i} title={t}>{t}</p>)}</div>)\n"

// segmentsPage renders, three times over, Suspense boundaries side by side, nested in each other,
// at the start and the end of their parents and one whose content never arrives, with text,
// attributes, an empty text and hoistable tags around them. Each boundary adds a child segment to
// the segment around it, so React writes the chunks of a segment between its children.
const segmentsPage = "import './host'\n" +
	"import { renderToString } from 'react-dom/server.edge'\n" +
	"import { Suspense, lazy } from 'react'\n" +
	"const Never = lazy(() => new Promise<never>(() => {}))\n" +
	"function Item({ n }: { n: number }) {\n" +
	"  return <li data-n={n} className={n % 2 ? 'odd' : undefined}>item {n}{''}<b>{n * 1.5}</b></li>\n" +
	"}\n" +
	"function Page() {\n" +
	"  return <main>\n" +
	"    <Suspense fallback=\"a\"><p>first</p></Suspense>\n" +
	"    <title>{'segments & <chunks>'}</title>\n" +
	"    <meta name=\"x\" content=\"y\" />\n" +
	"    <link rel=\"stylesheet\" href=\"/s.css\" precedence=\"default\" />\n" +
	"    <h1 title=\"t\">head {'&'} text</h1>\n" +
	"    <Suspense fallback=\"b\">\n" +
	"      <ul>{[1, 2, 3].map((n) => <Item key={n} n={n} />)}</ul>\n" +
	"      <Suspense fallback=\"c\"><Suspense fallback=\"d\">deep</Suspense>between<Item n={4} /></Suspense>\n" +
	"      tail\n" +
	"    </Suspense>\n" +
	"    <Suspense fallback=\"e\"><Never /></Suspense>\n" +
	"    {''}\n" +
	"    <Suspense fallback=\"f\">last</Suspense>\n" +
	"  </main>\n" +
	"}\n" +
	"globalThis.result = [0, 1, 2].map(() => renderToString(<Page />)).join('\\n')\n"

// React's string renderer hands the chunks of a segment one by one to the function that appends
// them to the HTML. The tifa plugin joins the chunks between two children of a segment and hands
// them over at once, and pages render the same as without that.
func TestSSRJoinsTheChunksOfEachSegment(t *testing.T) {
	root := copyTestdata(t, "ssr", true)
	writeTree(t, root, map[string]string{"segments.tsx": segmentsPage})
	code, printed := buildPrinting(t, root, "segments.tsx")
	if !joinedChunks.MatchString(code) {
		t.Error("the bundle does not join the chunks of a segment")
	}
	if strings.Contains(printed, "react-dom") {
		t.Errorf("the build prints:\n%s", printed)
	}
	joined := evalResult(t, code)
	for _, want := range []string{"<!--$--><p>first</p><!--/$-->", "<!--$--><!--$-->deep<!--/$-->between", "<!--$!--><template></template>e<!--/$-->", "<!--$-->last<!--/$-->"} {
		if !strings.Contains(joined, want) {
			t.Errorf("the page has no %s:\n%s", want, joined)
		}
	}
	changed := withReactDOM(t, "for (r = segment[childIdx]; chunkIdx < r.index; chunkIdx++)", "for (r = segment[childIdx]; r.index > chunkIdx; chunkIdx++)")
	writeTree(t, changed, map[string]string{"segments.tsx": segmentsPage})
	code, printed = buildPrinting(t, changed, "segments.tsx")
	if joinedChunks.MatchString(code) {
		t.Error("the bundle joins the chunks of a segment of a React DOM it does not know")
	}
	if !strings.Contains(printed, installedReact(t, "react-dom")+": ") || !strings.Contains(printed, "the tifa plugin does not join the chunks") {
		t.Errorf("the build prints:\n%s", printed)
	}
	if got := evalResult(t, code); got != joined {
		t.Errorf("the page renders otherwise without the joined chunks:\n%s\nwant:\n%s", got, joined)
	}
}

// joinedChunks finds the chunks of a segment joined by the tifa plugin in a minified bundle.
var joinedChunks = regexp.MustCompile("\\.slice\\([^()]*\\)\\.join\\(``\\)")

// stacksPage renders, three times over, elements of each kind React puts on its component
// stacks: function and class components, memo, forwardRef, context, fragments, keyed lists and
// Suspense boundaries, one of which throws. It also renders a component that throws outside a
// Suspense boundary, and records how many arguments onError gets and the errors.
const stacksPage = "import './host'\n" +
	"import { renderToString } from 'react-dom/server.edge'\n" +
	"import { Component, Fragment, Suspense, createContext, forwardRef, memo, useContext } from 'react'\n" +
	"const Theme = createContext('light')\n" +
	"function Leaf({ n }: { n: number }) {\n  return <i data-n={n}>{useContext(Theme)} {n}</i>\n}\n" +
	"const Memo = memo(Leaf)\n" +
	"const Ref = forwardRef<HTMLSpanElement, { n: number }>(({ n }, ref) => <span ref={ref}><Memo n={n} /></span>)\n" +
	"class Box extends Component<{ children: any }> {\n  render() {\n    return <section>{this.props.children}</section>\n  }\n}\n" +
	"function Broken(): never {\n  throw new Error('BROKEN')\n}\n" +
	"function Page() {\n" +
	"  return <Theme.Provider value=\"dark\">\n" +
	"    <Box>{[1, 2, 3].map((n) => <Fragment key={n}><Ref n={n} /><Leaf n={n} /></Fragment>)}</Box>\n" +
	"    <Suspense fallback=\"a\"><Box><Memo n={4} /></Box></Suspense>\n" +
	"    <Suspense fallback=\"b\"><Leaf n={5} /><Broken /></Suspense>\n" +
	"    <Theme.Consumer>{(theme) => <b>{theme}</b>}</Theme.Consumer>\n" +
	"  </Theme.Provider>\n" +
	"}\n" +
	"const lines: string[] = []\n" +
	"for (let i = 0; i < 3; i++) {\n" +
	"  const calls: string[] = []\n" +
	"  lines.push(renderToString(<Page />, { onError: function () { calls.push(arguments.length + ' ' + arguments[0].message) } } as any))\n" +
	"  lines.push(calls.join())\n" +
	"}\n" +
	"try {\n  renderToString(<Box><Broken /></Box>)\n} catch (err) {\n  lines.push('throws ' + (err as Error).message)\n}\n" +
	"globalThis.result = lines.join('\\n')\n"

// componentStack finds where React puts an element on a component stack in a minified bundle.
var componentStack = regexp.MustCompile(`componentStack=\{parent:[\w$]+\.componentStack,type:`)

// React's string renderer puts each element it renders on a component stack, which it only gives
// the error handler of renderToString. The tifa plugin drops what that handler gets besides the
// error, and the component stacks with it, and pages render the same as with them.
func TestSSRBuildsNoComponentStacks(t *testing.T) {
	root := copyTestdata(t, "ssr", true)
	writeTree(t, root, map[string]string{"stacks.tsx": stacksPage})
	code, printed := buildPrinting(t, root, "stacks.tsx")
	if componentStack.MatchString(code) {
		t.Error("the bundle builds component stacks")
	}
	if strings.Contains(printed, "react-dom") {
		t.Errorf("the build prints:\n%s", printed)
	}
	unstacked := evalResult(t, code)
	for _, want := range []string{"<i data-n=\"3\">dark<!-- --> <!-- -->3</i>", "<!--$!--><template></template>b<!--/$-->", "\n1 BROKEN\n", "throws BROKEN"} {
		if !strings.Contains(unstacked, want) {
			t.Errorf("the page has no %q:\n%s", want, unstacked)
		}
	}
	for name, change := range map[string][2]string{
		"stack":   {"task.componentStack = { parent: task.componentStack, type: node.type };", "task.componentStack = { type: node.type, parent: task.componentStack };"},
		"onError": {"function onError() {}", "function onError() { }"},
		// Another reader of the stacks: a call of getThrownInfo, and a read of a stack alone.
		"thrown": {"function onError() {}", "function tifaThrown(task) {\n  return getThrownInfo(task.componentStack);\n}\nfunction onError() {}"},
		"read":   {"function onError() {}", "function tifaStack(task) {\n  return task.componentStack;\n}\nfunction onError() {}"},
	} {
		changed := withReactDOM(t, change[0], change[1])
		writeTree(t, changed, map[string]string{"stacks.tsx": stacksPage})
		code, printed := buildPrinting(t, changed, "stacks.tsx")
		if name == "stack" && !regexp.MustCompile(`componentStack=\{type:`).MatchString(code) || name != "stack" && !componentStack.MatchString(code) {
			t.Errorf("%s: the bundle builds no component stacks", name)
		}
		if name != "onError" && !strings.Contains(printed, "the tifa plugin does not keep React from building component stacks") {
			t.Errorf("%s: the build prints:\n%s", name, printed)
		}
		if name == "onError" {
			continue // React's own onError: the errors go nowhere
		}
		if got := evalResult(t, code); got != unstacked {
			t.Errorf("%s: the page renders otherwise with component stacks:\n%s\nwant:\n%s", name, got, unstacked)
		}
	}
}

// namespacesPage imports React, React DOM and abort-controller, which are CommonJS packages, as
// namespaces, from a TSX module and from an .mjs one, which rolldown imports in Node mode. It
// renders through them and gives, for an export of each, whether its namespace has a plain value
// for it or a getter. An ES module that a CommonJS module requires declares the names of rolldown's
// helpers, so rolldown renames its own, as it does in larger apps.
const namespacesPage = "import './host'\n" +
	"import * as React from 'react'\n" +
	"import ReactDefault from 'react'\n" +
	"import * as ReactDOM from 'react-dom'\n" +
	"import * as AbortControllers from 'abort-controller'\n" +
	"import { renderToString } from 'react-dom/server.edge'\n" +
	"import { kind, nodeMode } from './node-mode.mjs'\n" +
	"import helpers from './helpers.cjs'\n" +
	"function Page() {\n  const [n] = React.useState(3)\n  return React.createElement('b', null, n, ReactDefault.Children.count([1, 2]))\n}\n" +
	"globalThis.result = [renderToString(React.createElement(Page)), kind(React, 'useState'), kind(ReactDOM, 'flushSync'),\n" +
	"  kind(AbortControllers, 'AbortController'), nodeMode(), ReactDefault === (React as any).default, helpers.names].join(' ')\n"

const nodeModeModule = "import * as R from 'react'\n" +
	"export const kind = (ns, name) => ('value' in Object.getOwnPropertyDescriptor(ns, name) ? 'value' : 'getter')\n" +
	"export const nodeMode = () => kind(R, 'useId') + ' ' + typeof R.default.useId\n"

// The modules that import React or React DOM as a namespace get plain values in place of getters,
// in Node mode too, and the other packages keep their getters.
func TestSSRGivesReactNamespacesPlainValues(t *testing.T) {
	root := copyTestdata(t, "ssr", true)
	writeTree(t, root, map[string]string{
		"namespaces.tsx": namespacesPage,
		"node-mode.mjs":  nodeModeModule,
		"helpers.cjs":    "module.exports = require('./helpers.mjs')\n",
		"helpers.mjs":    "var __toESM = 't', __defProp = 'd', __copyProps = 'c', __commonJSMin = 'm'\nexport const names = __toESM + __defProp + __copyProps + __commonJSMin\n",
	})
	code, printed := buildPrinting(t, root, "namespaces.tsx")
	if printed != "" {
		t.Errorf("the build prints:\n%s", printed)
	}
	if got, want := evalResult(t, code), "<b>3<!-- -->2</b> value value getter value function true tdcm"; got != want {
		t.Errorf("result = %q, want %q", got, want)
	}
}

// keyPathsPage renders, three times over, components of each kind with and without keys, nested
// in each other, useId, which React derives from the place of a component, and forms with
// useActionState and function actions, with and without a permalink. None of the actions is a
// server action.
const keyPathsPage = "import './host'\n" +
	"import { renderToString } from 'react-dom/server.edge'\n" +
	"import { Fragment, Suspense, forwardRef, memo, useActionState, useId } from 'react'\n" +
	"function Field({ label }: { label: string }) {\n  const id = useId()\n  return <label htmlFor={id}>{label}<input id={id} /></label>\n}\n" +
	"const Memo = memo(Field)\n" +
	"const Ref = forwardRef<HTMLDivElement, { n: number }>(({ n }, ref) => <div ref={ref}><Memo label={'m' + n} /></div>)\n" +
	"function Counter({ permalink }: { permalink?: string }) {\n" +
	"  const [count, increment, pending] = useActionState((n: number) => n + 1, 0, permalink)\n" +
	"  return <form action={increment}><output>{count} {String(pending)}</output><button formAction={increment}>+</button></form>\n" +
	"}\n" +
	"function Page() {\n" +
	"  return <main>\n" +
	"    {['a', 'b'].map((k) => <Fragment key={k}><Field label={k} /><Ref n={1} /></Fragment>)}\n" +
	"    <Field label=\"c\" />\n" +
	"    <Suspense fallback=\"x\"><Counter /><Counter permalink=\"/count\" /></Suspense>\n" +
	"    {[1, 2].map((n) => <Ref key={n} n={n} />)}\n" +
	"  </main>\n" +
	"}\n" +
	"globalThis.result = [0, 1, 2].map(() => renderToString(<Page />)).join('\\n')\n"

// keyPath finds the key path React makes for an element in a minified bundle, with the variable
// that holds the name of its component.
var keyPath = regexp.MustCompile(`\[[\w$]+\.keyPath,([\w$]+),[\w$]+\]`)

// namesInKeyPaths reports whether a minified bundle puts the names of components into their key
// paths: whether the last value given to the variable of the name before the key path is another
// than null.
func namesInKeyPaths(t *testing.T, code string) bool {
	t.Helper()
	m := keyPath.FindStringSubmatchIndex(code)
	if m == nil {
		t.Fatal("the bundle makes no key paths")
	}
	name := code[m[2]:m[3]]
	values := regexp.MustCompile(`[,;{(]`+regexp.QuoteMeta(name)+`=([^,;]+)`).FindAllStringSubmatch(code[max(0, m[0]-500):m[0]], -1)
	if values == nil {
		t.Fatalf("the bundle gives %s no value before %s", name, code[m[0]:m[1]])
	}
	return values[len(values)-1][1] != "null"
}

// React's string renderer puts the name of each component it renders into the path of keys of the
// component, which only server actions read. The tifa plugin leaves the names out, and pages
// render the same as with them.
func TestSSRLeavesComponentNamesOutOfKeyPaths(t *testing.T) {
	root := copyTestdata(t, "ssr", true)
	writeTree(t, root, map[string]string{"keys.tsx": keyPathsPage})
	code, printed := buildPrinting(t, root, "keys.tsx")
	if namesInKeyPaths(t, code) {
		t.Error("the bundle puts the names of components into their key paths")
	}
	if printed != "" {
		t.Errorf("the build prints:\n%s", printed)
	}
	unnamed := evalResult(t, code)
	for _, want := range []string{"<label for=\"_R_", "<output>0<!-- --> <!-- -->false</output>", "javascript:throw new Error("} {
		if !strings.Contains(unnamed, want) {
			t.Errorf("the page has no %q:\n%s", want, unnamed)
		}
	}
	for name, change := range map[string][2]string{
		"names":     {"name = getComponentNameFromType(type),\n", "name = (getComponentNameFromType(type)),\n"},
		"formState": {"    void 0,\n    void 0\n  );\n  children.flushScheduled", "    void 0,\n    globalThis.formState\n  );\n  children.flushScheduled"},
		"request":   {"    onFatalError,\n    formState\n  );", "    onFatalError,\n    globalThis.formState\n  );"},
		// Another reader of the names: a key from a key path, and the name of a key path.
		"key":  {"function onError() {}", "function tifaKey(keyPath) {\n  return JSON.stringify([keyPath, null, 0]);\n}\nfunction onError() {}"},
		"name": {"function onError() {}", "function tifaName(keyPath) {\n  return keyPath[1];\n}\nfunction onError() {}"},
	} {
		changed := withReactDOM(t, change[0], change[1])
		writeTree(t, changed, map[string]string{"keys.tsx": keyPathsPage})
		code, printed := buildPrinting(t, changed, "keys.tsx")
		if !namesInKeyPaths(t, code) {
			t.Errorf("%s: the bundle leaves the names of components out of their key paths", name)
		}
		if !strings.Contains(printed, installedReact(t, "react-dom")+": ") || !strings.Contains(printed, "the tifa plugin does not leave the names of components") {
			t.Errorf("%s: the build prints:\n%s", name, printed)
		}
		if got := evalResult(t, code); got != unnamed {
			t.Errorf("%s: the page renders otherwise with the names:\n%s\nwant:\n%s", name, got, unnamed)
		}
	}
}

// formActionModule makes an action with $$FORM_ACTION, as a server action has, by hand, since tifa
// has no server actions. Its bound action gives a form a field that React fills with the key of the
// state of useActionState.
const formActionModule = "export function makeAction() {\n" +
	"  const action: any = (n: number) => n + 1\n" +
	"  action.$$FORM_ACTION = () => ({})\n" +
	"  action.bind = (self: unknown, state: number) => {\n" +
	"    const bound: any = Function.prototype.bind.call(action, self, state)\n" +
	"    bound.$$FORM_ACTION = () => {\n" +
	"      const entries: [string, string][] = []\n" +
	"      return { action: '/count', data: { append: (k: string, v: string) => entries.push([k, v]), forEach: (f: any, self: unknown) => entries.forEach(([k, v]) => f.call(self, v, k)) } }\n" +
	"    }\n" +
	"    return bound\n" +
	"  }\n" +
	"  return action\n" +
	"}\n"

// plainActionModule makes the actions of an application without server actions.
const plainActionModule = "export function makeAction() {\n  return (n: number) => n + 1\n}\n"

// formActionPage renders four forms with useActionState and an action that has $$FORM_ACTION,
// each in a place of its own, and gives the hidden fields that React writes into them.
const formActionPage = "import './host'\n" +
	"import { renderToString } from 'react-dom/server.edge'\n" +
	"import { Fragment, useActionState } from 'react'\n" +
	"import { makeAction } from './action'\n" +
	"function Counter() {\n" +
	"  const [count, increment] = useActionState(makeAction(), 0)\n" +
	"  return <form action={increment}><output>{count}</output></form>\n" +
	"}\n" +
	"function Page() {\n" +
	"  return <main><Counter />{[1, 2].map((n) => <Fragment key={n}><div><Counter /></div></Fragment>)}<section><Counter /></section></main>\n" +
	"}\n" +
	"globalThis.result = renderToString(<Page />)\n"

// suspensePage renders boundaries whose content suspends, one that throws, and one inside another,
// with forms that useActionState makes in their fallbacks, each in a place of its own. Their
// key paths are the ones React makes for a fallback.
const suspensePage = "import './host'\n" +
	"import { renderToString } from 'react-dom/server.edge'\n" +
	"import { Suspense, use, useActionState } from 'react'\n" +
	"import { makeAction } from './action'\n" +
	"const never = new Promise(() => {})\n" +
	"function Suspends() {\n  use(never)\n  return null\n}\n" +
	"function Throws(): null {\n  throw new Error('boom')\n}\n" +
	"function Counter({ tag }: { tag: string }) {\n" +
	"  const [count, increment] = useActionState(makeAction(), 0)\n" +
	"  const [other, bump] = useActionState(makeAction(), 5)\n" +
	"  return <form action={increment}><output>{tag}{count}{other}</output><button formAction={bump}>+</button></form>\n" +
	"}\n" +
	"function Page() {\n" +
	"  return <main>\n" +
	"    <Suspense fallback={<section><Counter tag=\"a\" /><div><Counter tag=\"b\" /></div></section>}><Suspends /></Suspense>\n" +
	"    <Suspense fallback={<aside><Counter tag=\"c\" /><Counter tag=\"d\" /></aside>}><Throws /></Suspense>\n" +
	"    <Suspense fallback={<Counter tag=\"e\" />}><Suspense fallback={<Counter tag=\"f\" />}><Suspends /></Suspense></Suspense>\n" +
	"  </main>\n" +
	"}\n" +
	"globalThis.result = renderToString(<Page />)\n"

// keyPathCondition finds the key path that React makes for an element in a minified bundle when
// the bundle makes it only if a variable says so.
var keyPathCondition = regexp.MustCompile(`[\w$]+\?\[[\w$]+\.keyPath,[\w$]+,[\w$]+\]:null`)

// unreviewedKeyPaths is what the build prints for a string renderer that has a part (a function, a
// variable, a statement at the top, or their order) the plugin has not read to the end.
const unreviewedKeyPaths = "parts the tifa plugin has not read"

// changeKeyPathReader changes how renderWithHooks hands a key path on, in a way that changes
// nothing a page can see. It is the smallest change of a function that reads key paths.
func changeKeyPathReader(s string) string {
	return strings.Replace(s, "currentlyRenderingKeyPath = keyPath;", "currentlyRenderingKeyPath = (0, keyPath);", 1)
}

// React makes a key path for each element it renders, which only useActionState with a server
// action and the fallback of a Suspense boundary read. The tifa plugin makes them only when a
// module has $$FORM_ACTION in its code, and pages render the same.
func TestSSRMakesKeyPathsOnlyForServerActions(t *testing.T) {
	root := copyTestdata(t, "ssr", true)
	writeTree(t, root, map[string]string{"keys.tsx": keyPathsPage})
	code, printed := buildPrinting(t, root, "keys.tsx")
	if !keyPathCondition.MatchString(code) {
		t.Error("the bundle makes a key path for each element whatever its modules have")
	}
	if strings.Contains(code, "tifaFormActions = true") {
		t.Error("the bundle sets tifaFormActions with no module that has $$FORM_ACTION")
	}
	if printed != "" {
		t.Errorf("the build prints:\n%s", printed)
	}
	without := evalResult(t, code)

	// A module of the application that makes an action with $$FORM_ACTION makes the bundle make
	// its key paths, with no other help.
	writeTree(t, root, map[string]string{
		"keys.tsx":  "import './action'\n" + keyPathsPage,
		"action.ts": formActionModule,
	})
	code, printed = buildPrinting(t, root, "keys.tsx")
	if !strings.HasPrefix(code, "globalThis.tifaFormActions = true;\n") {
		t.Errorf("the bundle of a module with $$FORM_ACTION does not start by setting tifaFormActions:\n%.80s", code)
	}
	if !strings.Contains(printed, "action.ts: has $$FORM_ACTION in its code") {
		t.Errorf("the build prints:\n%s", printed)
	}
	if got := evalResult(t, code); got != without {
		t.Errorf("the page renders otherwise with key paths:\n%s\nwant:\n%s", got, without)
	}
}

// The key that useActionState writes into a form with a server action does not change with the
// plugin that leaves key paths out: it is what React DOM gives with the key paths of every
// element, but for the names of the components.
func TestSSRKeyOfAServerActionKeepsItsKeyPath(t *testing.T) {
	root := copyTestdata(t, "ssr", true)
	writeTree(t, root, map[string]string{"actions.tsx": formActionPage, "action.ts": formActionModule})
	code, _ := buildPrinting(t, root, "actions.tsx")
	var keys []string
	for _, m := range regexp.MustCompile(`name="\$ACTION_KEY" value="(k\d+)"`).FindAllStringSubmatch(evalResult(t, code), -1) {
		keys = append(keys, m[1])
	}
	want := []string{"k2365358841", "k1132176831", "k4141456957", "k2692355043"}
	if !slices.Equal(keys, want) {
		t.Errorf("the keys are %v, want %v", keys, want)
	}
}

// The plugin leaves the names of components and the key paths out only in a string renderer of which
// every part is one it has read to the end (reviewedReactDOM). A change that is no change of a
// part keeps both, and the build prints nothing: white space, a comment, brackets, the names a
// function declares, the numbers on the names the compiler made.
func TestSSRMakesNoKeyPathsWhenNoPartOfTheRendererChanges(t *testing.T) {
	root := copyTestdata(t, "ssr", true)
	writeTree(t, root, map[string]string{"keys.tsx": keyPathsPage})
	code, _ := buildPrinting(t, root, "keys.tsx")
	reviewed := evalResult(t, code)
	for name, change := range map[string]func(string) string{
		"a space at the end":     func(s string) string { return s + " " },
		"a comment at the start": func(s string) string { return "/**/" + s },
		"white space and a comment inside a function": func(s string) string {
			return strings.Replace(s, "currentlyRenderingKeyPath = keyPath;", "currentlyRenderingKeyPath =\n    keyPath ; // saved", 1)
		},
		"brackets round a read": func(s string) string {
			return strings.Replace(s, "currentlyRenderingKeyPath = keyPath;", "currentlyRenderingKeyPath = (keyPath);", 1)
		},
		"other names for the variables of a function": func(s string) string {
			start := strings.Index(s, "function renderChildrenArray(")
			end := start + strings.Index(s[start+1:], "\nfunction ") + 1
			return s[:start] + strings.ReplaceAll(s[start:end], "prevKeyPath", "savedPath") + s[end:]
		},
		"other numbers on the names the compiler made": func(s string) string {
			return regexp.MustCompile(`\bprevKeyPath\$(\d+)\b`).ReplaceAllString(s, "prevKeyPath$$9${1}")
		},
	} {
		changed := withChangedReactDOM(t, func(s string) string {
			c := change(s)
			if c == s {
				t.Fatalf("%s: the change did not change the file", name)
			}
			return c
		})
		writeTree(t, changed, map[string]string{"keys.tsx": keyPathsPage})
		code, printed := buildPrinting(t, changed, "keys.tsx")
		if !keyPathCondition.MatchString(code) || namesInKeyPaths(t, code) {
			t.Errorf("%s: the bundle makes key paths or keeps the names", name)
		}
		if printed != "" {
			t.Errorf("%s: the build prints:\n%s", name, printed)
		}
		if got := evalResult(t, code); got != reviewed {
			t.Errorf("%s: the page renders otherwise:\n%s\nwant:\n%s", name, got, reviewed)
		}
	}
}

// A string renderer with any part changed, added or moved is not one the plugin has read: the build
// prints one warning that names the part, and React makes its key paths and keeps the names of
// components, both, as one decision. The changes are small ones in the functions that read key
// paths, a new function, a variable, the version line, and what a review found to get past the
// first two versions of the check: a read of the key path by a name in a string, in a template or in
// a destructuring key, an enumeration of the task that holds it (for in, spread, Object.assign,
// Reflect.get), a read of its name, a return that a line break ends, and a letter next to return.
func TestSSRKeepsKeyPathsAndNamesWhenAPartOfTheRendererChanged(t *testing.T) {
	root := copyTestdata(t, "ssr", true)
	writeTree(t, root, map[string]string{"keys.tsx": keyPathsPage})
	code, _ := buildPrinting(t, root, "keys.tsx")
	reviewed := evalResult(t, code)
	// Inside getTreeId, which no other change of the plugin reads, so the build prints one warning.
	inGetTreeId := func(body string) func(string) string {
		return func(s string) string {
			return strings.Replace(s, "function getTreeId(context) {\n", "function getTreeId(context) {\n"+body, 1)
		}
	}
	for _, c := range []struct {
		name, part string
		change     func(string) string
		samePage   bool // the change leaves the page as it was
	}{
		{"a function that hands a key path on", "renderWithHooks", changeKeyPathReader, true},
		{"a function the plugin rewrites", "renderChildrenArray", func(s string) string {
			return strings.Replace(s, "var prevKeyPath = task.keyPath;\n  if (\n    -1 !== childIndex", "var prevKeyPath = (0, task.keyPath);\n  if (\n    -1 !== childIndex", 1)
		}, true},
		{"the function that makes the key path of an element", "retryNode", func(s string) string {
			return strings.Replace(s, "task.keyPath = key;", "task.keyPath = (0, key);", 1)
		}, true},
		{"the function that makes the key path of a fallback", "renderElement", func(s string) string {
			return strings.Replace(s, "task.keyPath = fallbackKeyPath;", "task.keyPath = (0, fallbackKeyPath);", 1)
		}, true},
		{"a variable that holds a key path", "currentlyRenderingKeyPath", func(s string) string {
			return strings.Replace(s, "currentlyRenderingKeyPath = null,", "currentlyRenderingKeyPath = (0, null),", 1)
		}, true},
		{"a function that reads no key path", "pushTreeContext", func(s string) string {
			return strings.Replace(s, "var baseIdWithLeadingBit = baseContext.id;", "var baseIdWithLeadingBit = baseContext.id, tifaLength = baseContext.length;", 1)
		}, true},
		{"a new function", "tifaUnrelated", func(s string) string {
			return strings.Replace(s, "function onError() {}", "function onError() {}\nfunction tifaUnrelated(a) {\n  return a + 1;\n}", 1)
		}, true},
		{"a new variable at the top", "the order of the top level", func(s string) string {
			return strings.Replace(s, "function pushTreeContext(", "var tifaUnrelated = 1;\nfunction pushTreeContext(", 1)
		}, true},
		{"the version line", "the order of the top level", func(s string) string {
			return strings.Replace(s, `exports.version = "`+installedVersion(t, "react-dom")+`"`, `exports.version = "99.0.0"`, 1)
		}, true},
		{"a read of the key path by the name in a string", "getTreeId", inGetTreeId("  void context[\"keyPath\"];\n"), true},
		{"a read of the key path by a destructuring key in a string", "getTreeId", inGetTreeId("  var { \"keyPath\": tifaPath } = context;\n  void tifaPath;\n"), true},
		{"a read of the key path by a template", "getTreeId", inGetTreeId("  void context[`keyPath`];\n"), true},
		{"an enumeration of the task with for in", "getTreeId", inGetTreeId("  for (var prop in context) if (Array.isArray(context[prop])) context = 0;\n"), false},
		{"a copy of the task with a spread", "getTreeId", inGetTreeId("  var copy = { ...context };\n  for (var prop in copy) if (Array.isArray(copy[prop])) context = 0;\n"), false},
		{"a copy of the task with Object.assign", "getTreeId", inGetTreeId("  var copy = Object.assign({}, context);\n  for (var prop in copy) if (Array.isArray(copy[prop])) context = 0;\n"), false},
		{"a read of the key path with Reflect", "getTreeId", inGetTreeId("  if (Reflect.get(context, \"key\" + \"Path\")) context = 0;\n"), false},
		{"a read of the name in the key path", "getTreeId", inGetTreeId("  var p = context[\"keyPath\"];\n  if (p && p[1]) context = 0;\n"), false},
		{"a return that a line break ends", "renderWithHooks", func(s string) string {
			return strings.Replace(s, "  resetHooksState();\n  return request;\n}\nfunction finishFunctionComponent", "  resetHooksState();\n  return\n  request;\n}\nfunction finishFunctionComponent", 1)
		}, false},
		{"a keyword that a letter runs into", "renderWithHooks", func(s string) string {
			return strings.Replace(s, "  resetHooksState();\n  return request;\n}\nfunction finishFunctionComponent", "  resetHooksState();\n  returnα;\n}\nfunction finishFunctionComponent", 1)
		}, false},
		{"a changed line of a function that reads one", "renderSuspenseListRows", func(s string) string {
			return strings.Replace(s, "task.keyPath = keyPath;\n  keyPath = rows.length;", "task.keyPath = keyPath;\n  keyPath = rows.length + 0;", 1)
		}, true},
	} {
		changed := withChangedReactDOM(t, func(s string) string {
			changed := c.change(s)
			if changed == s {
				t.Fatalf("%s: the change did not change the file", c.name)
			}
			return changed
		})
		writeTree(t, changed, map[string]string{"keys.tsx": keyPathsPage})
		code, printed := buildPrinting(t, changed, "keys.tsx")
		if keyPathCondition.MatchString(code) {
			t.Errorf("%s: the bundle leaves key paths out of a renderer with a part the plugin has not read", c.name)
		}
		if !namesInKeyPaths(t, code) {
			t.Errorf("%s: the bundle leaves the names of components out of a renderer with a part the plugin has not read", c.name)
		}
		// renderElement is also a part the start and end tags of the engine stand for, which gives a
		// warning of its own.
		warnings := 1
		if c.part == "renderElement" {
			warnings = 2
		}
		if n := strings.Count(printed, notRecognized); n != warnings || !strings.Contains(printed, installedReact(t, "react-dom")+": ") {
			t.Errorf("%s: the build prints:\n%s", c.name, printed)
		}
		if !strings.Contains(printed, unreviewedKeyPaths+": ") || !strings.Contains(printed, c.part) || !strings.Contains(printed, "does not leave the names of components or the key paths out") {
			t.Errorf("%s: the build prints:\n%s", c.name, printed)
		}
		if !c.samePage {
			continue
		}
		if got := evalResult(t, code); got != reviewed {
			t.Errorf("%s: the page renders otherwise:\n%s\nwant:\n%s", c.name, got, reviewed)
		}
	}
}

// topLevelFunction returns the text of the function declaration name at the top of source, from
// "function" to its closing brace.
func topLevelFunction(t *testing.T, source, name string) string {
	t.Helper()
	start := strings.Index(source, "\nfunction "+name+"(")
	if start < 0 {
		t.Fatalf("the string renderer has no function %s", name)
	}
	start++
	end := start + strings.Index(source[start:], "\n}\n") + len("\n}")
	return source[start:end]
}

// The plugin knows a part by its name and its body together. Parts that were reviewed, put where
// they were not, are not: two functions with their bodies swapped, a function with a copy of the
// body of another that was reviewed, two functions that change places, two variables at the top that
// change places. The build warns, and React keeps the key paths and the names of components.
func TestSSRKeepsKeyPathsAndNamesWhenReviewedPartsAreInTheWrongPlace(t *testing.T) {
	root := copyTestdata(t, "ssr", true)
	writeTree(t, root, map[string]string{"keys.tsx": keyPathsPage})
	code, _ := buildPrinting(t, root, "keys.tsx")
	if !keyPathCondition.MatchString(code) || namesInKeyPaths(t, code) {
		t.Fatal("the renderer as it is does not leave out the key paths and the names")
	}
	// A function's text after its name, its parameters and its body.
	after := func(text, name string) string { return strings.TrimPrefix(text, "function "+name) }
	for _, c := range []struct {
		name, part string
		change     func(string) string
	}{
		{"two bodies swapped", "getTreeId", func(s string) string {
			a, b := topLevelFunction(t, s, "getTreeId"), topLevelFunction(t, s, "pushTreeContext")
			s = strings.Replace(s, a, "@@A@@", 1)
			s = strings.Replace(s, b, "function pushTreeContext"+after(a, "getTreeId"), 1)
			return strings.Replace(s, "@@A@@", "function getTreeId"+after(b, "pushTreeContext"), 1)
		}},
		{"a body replaced with another reviewed body", "getTreeId", func(s string) string {
			a, b := topLevelFunction(t, s, "getTreeId"), topLevelFunction(t, s, "pushTreeContext")
			return strings.Replace(s, a, "function getTreeId"+after(b, "pushTreeContext"), 1)
		}},
		{"two functions that change places", "the order of the top level", func(s string) string {
			a, b := topLevelFunction(t, s, "getTreeId"), topLevelFunction(t, s, "pushTreeContext")
			return strings.Replace(s, a+"\n"+b, b+"\n"+a, 1)
		}},
		{"two variables that change places", "the order of the top level", func(s string) string {
			a := "var regexForJSStringsInInstructionScripts = /[<\\u2028\\u2029]/g;"
			b := "var regexForJSStringsInScripts = /[&><\\u2028\\u2029]/g;"
			if !strings.Contains(s, a) || !strings.Contains(s, b) {
				t.Fatal("the string renderer has not the two variables")
			}
			s = strings.Replace(s, a, "@@A@@", 1)
			s = strings.Replace(s, b, a, 1)
			return strings.Replace(s, "@@A@@", b, 1)
		}},
	} {
		changed := withChangedReactDOM(t, func(s string) string {
			changed := c.change(s)
			if changed == s {
				t.Fatalf("%s: the change did not change the file", c.name)
			}
			return changed
		})
		writeTree(t, changed, map[string]string{"keys.tsx": keyPathsPage})
		code, printed := buildPrinting(t, changed, "keys.tsx")
		if keyPathCondition.MatchString(code) || !namesInKeyPaths(t, code) {
			t.Errorf("%s: the bundle leaves out key paths or names of a renderer with parts in the wrong place", c.name)
		}
		if strings.Count(printed, notRecognized) != 1 || !strings.Contains(printed, unreviewedKeyPaths+": ") || !strings.Contains(printed, c.part) {
			t.Errorf("%s: the build prints:\n%s", c.name, printed)
		}
	}
}

// describeNativeComponentFrame has a catch (x) whose body declares var control. With control renamed
// x, the var initializer writes the parameter of the catch clause and no variable of the function,
// and the stack the function reads changes. The fingerprint tells the two apart, so the build warns
// and keeps the key paths and the names of components.
func TestSSRKeepsKeyPathsAndNamesWhenAVarMeetsACatchParameter(t *testing.T) {
	changed := withChangedReactDOM(t, func(s string) string {
		text := topLevelFunction(t, s, "describeNativeComponentFrame")
		if !strings.Contains(text, "catch (x) {") {
			t.Fatal("describeNativeComponentFrame has no catch (x)")
		}
		return strings.Replace(s, text, regexp.MustCompile(`\bcontrol\b`).ReplaceAllString(text, "x"), 1)
	})
	writeTree(t, changed, map[string]string{"keys.tsx": keyPathsPage})
	code, printed := buildPrinting(t, changed, "keys.tsx")
	if keyPathCondition.MatchString(code) || !namesInKeyPaths(t, code) {
		t.Error("the bundle leaves out key paths or names of a renderer with a var that a catch parameter hides")
	}
	if strings.Count(printed, notRecognized) != 1 || !strings.Contains(printed, unreviewedKeyPaths+": describeNativeComponentFrame") {
		t.Errorf("the build prints:\n%s", printed)
	}
}

// A warning that names parts lists twenty and then counts the rest.
func TestSSRNamesAtMostTwentyPartsOfARendererItHasNotRead(t *testing.T) {
	changed := withChangedReactDOM(t, func(s string) string {
		var add strings.Builder
		for i := 0; i < 25; i++ {
			fmt.Fprintf(&add, "function tifaNew%d() {}\n", i)
		}
		return strings.Replace(s, "function onError() {}", add.String()+"function onError() {}", 1)
	})
	writeTree(t, changed, map[string]string{"keys.tsx": keyPathsPage})
	_, printed := buildPrinting(t, changed, "keys.tsx")
	if !strings.Contains(printed, "26 parts the tifa plugin has not read: ") || !strings.Contains(printed, " and 6 more") || strings.Contains(printed, "tifaNew24") {
		t.Errorf("the build prints:\n%s", printed)
	}
}

// Boundaries whose content suspends or throws, with several useActionState in their fallbacks, give
// the same HTML with the key paths left out as with all of them, both with plain actions (the
// bundle makes none) and with actions that have $$FORM_ACTION (it makes them all, and each key is
// what it was).
func TestSSRSuspenseFallbacksRenderTheSameWithoutKeyPaths(t *testing.T) {
	unreviewed := changeKeyPathReader
	for _, c := range []struct {
		name, module string
		flagged      bool
	}{
		{"plain actions", plainActionModule, false},
		{"actions with $$FORM_ACTION", formActionModule, true},
	} {
		files := map[string]string{"suspense.tsx": suspensePage, "action.ts": c.module}
		root := copyTestdata(t, "ssr", true)
		writeTree(t, root, files)
		code, _ := buildPrinting(t, root, "suspense.tsx")
		if got := strings.HasPrefix(code, "globalThis.tifaFormActions = true;\n"); got != c.flagged {
			t.Errorf("%s: the bundle sets tifaFormActions: %v, want %v", c.name, got, c.flagged)
		}
		if got := keyPathCondition.MatchString(code); !got {
			t.Errorf("%s: the bundle has no conditional key path", c.name)
		}
		html := evalResult(t, code)
		if !strings.Contains(html, "<output>a") || !strings.Contains(html, "<output>c") || !strings.Contains(html, "<output>f") {
			t.Errorf("%s: the page has no fallbacks:\n%s", c.name, html)
		}
		forms := regexp.MustCompile(`name="\$ACTION_KEY" value="(k\d+)"`).FindAllStringSubmatch(html, -1)
		if c.flagged {
			seen := map[string]bool{}
			for _, m := range forms {
				seen[m[1]] = true
			}
			if len(forms) < 4 || len(seen) != len(forms) {
				t.Errorf("%s: %d keys, %d of them different", c.name, len(forms), len(seen))
			}
		} else if len(forms) != 0 {
			t.Errorf("%s: plain actions write %d keys", c.name, len(forms))
		}
		// The renderer as the plugin knew it before: every key path made.
		changed := withChangedReactDOM(t, unreviewed)
		writeTree(t, changed, files)
		oldCode, _ := buildPrinting(t, changed, "suspense.tsx")
		if keyPathCondition.MatchString(oldCode) {
			t.Errorf("%s: the bundle of the unreviewed renderer has a conditional key path", c.name)
		}
		// The renderer as the plugin does not know it keeps the names of components, which the key
		// of a server action is hashed from, so those keys differ and the rest of the page does not.
		old := evalResult(t, oldCode)
		key := regexp.MustCompile(`value="k\d+"`)
		if c.flagged {
			old, html = key.ReplaceAllString(old, `value="k"`), key.ReplaceAllString(html, `value="k"`)
		}
		if old != html {
			t.Errorf("%s: the page renders otherwise without key paths:\n%s\nwant:\n%s", c.name, html, old)
		}
	}
}

// A server action has a $$FORM_ACTION, and React writes a key for its form state from the key path
// of the component, names included. tifa has no server actions, and the build warns of each module
// with $$FORM_ACTION in its code.
func TestSSRWarnsOfServerActions(t *testing.T) {
	root := copyTestdata(t, "ssr", true)
	writeTree(t, root, map[string]string{
		"actions.tsx": "import './host'\nimport { renderToString } from 'react-dom/server.edge'\nimport { action } from './action'\n" +
			"globalThis.result = renderToString(<form action={action}></form>)\n",
		"action.ts": "export function action() {}\n(action as any).$$FORM_ACTION = () => ({ name: 'a', action: '/a' })\n",
	})
	_, printed := buildPrinting(t, root, "actions.tsx")
	if !strings.Contains(printed, "action.ts: has $$FORM_ACTION in its code") {
		t.Errorf("the build prints:\n%s", printed)
	}
}

// The tifa plugin leaves the names of components out of their key paths because the server
// renders with the string renderer, whose renderToString and prerenderToString take no form state.
// The runtime imports no other renderer.
func TestRuntimeRendersOnlyWithTheStringRenderer(t *testing.T) {
	server, err := js.Runtime.ReadFile("runtime/server.tsx")
	if err != nil {
		t.Fatal(err)
	}
	imports := regexp.MustCompile(`import\s*(\{[^}]*\}|[\w$*][^'"]*)\s*from\s*['"](react-dom[^'"]*)['"]`).FindAllStringSubmatch(string(server), -1)
	if len(imports) != 1 || imports[0][2] != "react-dom/server.edge" || strings.Join(strings.Fields(imports[0][1]), " ") != "{ prerenderToString }" {
		t.Errorf("js/runtime/server.tsx imports %q from React DOM, want only prerenderToString", imports)
	}
}

// switchesPage renders each name of NAMES, which the test replaces with a JSON list, and names
// that are no case of React's switches, as the tag of an element alone, with props and children,
// and inside each element that gives its children another format context, and as a prop of a few
// elements with values of each type. Each render goes on a line of its own, or the error it
// throws.
const switchesPage = "import './host'\n" +
	"import { renderToString } from 'react-dom/server.edge'\n" +
	"import { createElement as h } from 'react'\n" +
	"const names: string[] = [...NAMES, 'id', 'type', 'name', 'aria-label', 'data-x', 'my-element', 'fooBar', 'onclick',\n" +
	"  'xlinkHref', 'xml:lang', 'font-face', 'annotation-xml', 'missing-glyph', 'unknown', '', 'constructor', '__proto__', 'toString']\n" +
	"const parents = ['svg', 'math', 'foreignObject', 'select', 'optgroup', 'table', 'thead', 'tbody', 'tfoot', 'tr',\n" +
	"  'colgroup', 'noscript', 'head', 'html', 'body', 'p', 'picture', 'template']\n" +
	"const hosts = ['div', 'input', 'select', 'option', 'img', 'link', 'meta', 'script', 'style', 'title', 'textarea', 'svg', 'a', 'button', 'form', 'my-element']\n" +
	"const values: unknown[] = ['text', '', 'a & \"b\" <c>', 0, -1.5, NaN, true, false, null, undefined,\n" +
	"  () => {}, Symbol('s'), {}, ['a', 'b'], { __html: '<i>x</i>' }, 10n, { color: 'red', fontSize: 12 }]\n" +
	"const lines: string[] = []\n" +
	"const render = (element: any) => {\n" +
	"  try {\n" +
	"    lines.push(renderToString(element))\n" +
	"  } catch (err) {\n" +
	"    lines.push('throws ' + (err as Error).message)\n" +
	"  }\n" +
	"}\n" +
	"for (const name of names) {\n" +
	"  render(h(name, null))\n" +
	"  const element = h(name, { className: 'c', id: 'i', value: 'v', href: '/h', rel: 'stylesheet', precedence: 'p', src: '/s.js', async: true }, 'text')\n" +
	"  render(element)\n" +
	"  for (const parent of parents) render(h(parent, null, element, h(name, null)))\n" +
	"  for (const host of hosts) for (const value of values) render(h(host, { [name]: value }))\n" +
	"}\n" +
	"globalThis.result = lines.join('\\n')\n"

// The tifa plugin puts a Set check in front of the long switches on strings in React's string
// renderer, and pages render the same as without them.
func TestSSRGuardsTheSwitchesOfReact(t *testing.T) {
	renderer := filepath.Join(testModules(t), "react-dom", "cjs", "react-dom-server-legacy.browser.production.js")
	switches := guardedOnNode(t, []string{renderer}, true)[0].Switches
	if len(switches) == 0 {
		t.Fatal("guardSwitches changes no switch of React DOM")
	}
	var names []string
	for _, s := range switches {
		names = append(names, s.Cases...)
	}
	list, err := json.Marshal(names)
	if err != nil {
		t.Fatal(err)
	}
	page := strings.Replace(switchesPage, "NAMES", string(list), 1)
	root := copyTestdata(t, "ssr", true)
	writeTree(t, root, map[string]string{"switches.tsx": page})
	code, printed := buildPrinting(t, root, "switches.tsx")
	if got := len(guardedSwitch.FindAllString(code, -1)); got != len(switches) {
		t.Errorf("the bundle has %d switches with a Set check, want %d", got, len(switches))
	}
	if strings.Contains(printed, "react-dom") {
		t.Errorf("the build prints:\n%s", printed)
	}
	guarded := evalResult(t, code)
	for _, want := range []string{"<div id=\"text\"></div>", "<input type=\"\"/>", "<svg><foreignObject class=\"c\"", "throws "} {
		if !strings.Contains(guarded, want) {
			t.Errorf("the page has no %s", want)
		}
	}
	// (0, x) compares the same value as x, but is no identifier, so the plugin changes no switch.
	plain := withChangedReactDOM(t, func(source string) string {
		return regexp.MustCompile(`switch \(([\w$]+)\) \{`).ReplaceAllString(source, "switch ((0, $1)) {")
	})
	writeTree(t, plain, map[string]string{"switches.tsx": page})
	code, printed = buildPrinting(t, plain, "switches.tsx")
	if guardedSwitch.MatchString(code) {
		t.Error("the bundle of a React DOM without switches on names has a switch with a Set check")
	}
	if !strings.Contains(printed, installedReact(t, "react-dom")+": ") || !strings.Contains(printed, "has no switch the tifa plugin can put a Set check in front of") {
		t.Errorf("the build prints:\n%s", printed)
	}
	got := strings.Split(evalResult(t, code), "\n")
	want := strings.Split(guarded, "\n")
	if len(got) != len(want) {
		t.Fatalf("the page has %d renders without the Set checks, %d with them", len(got), len(want))
	}
	for i := range got {
		if got[i] != want[i] {
			t.Errorf("render %d is otherwise without the Set checks:\n%s\nwant:\n%s", i, got[i], want[i])
			break
		}
	}
}

// The tifa plugin puts a Set check in front of a switch of React DOM after the code its other
// changes make shorter or longer, at the end of the renderer too.
func TestSSRGuardsTheSwitchesAfterTheOtherChanges(t *testing.T) {
	renderer := filepath.Join(testModules(t), "react-dom", "cjs", "react-dom-server-legacy.browser.production.js")
	switches := guardedOnNode(t, []string{renderer}, true)[0].Switches
	cases := ""
	for _, c := range "abcdefgh" {
		cases += "    case \"" + string(c) + "\":\n"
	}
	last := "function tifaSwitch(name) {\n  switch (name) {\n" + cases + "      return 1;\n    default:\n      return 0;\n  }\n}\n" +
		"globalThis.tifaSwitched = tifaSwitch(\"c\") + tifaSwitch(\"z\");\nfunction onError() {}"
	changed := withReactDOM(t, "function onError() {}", last)
	writeTree(t, changed, map[string]string{"keys.tsx": keyPathsPage + "globalThis.result += '\\n' + (globalThis as any).tifaSwitched\n"})
	code, printed := buildPrinting(t, changed, "keys.tsx")
	if got := len(guardedSwitch.FindAllString(code, -1)); got != len(switches)+1 {
		t.Errorf("the bundle has %d switches with a Set check, want %d", got, len(switches)+1)
	}
	// The new function is a part the plugin has not read, so it warns of that and of nothing else.
	if strings.Count(printed, notRecognized) != 1 || !strings.Contains(printed, unreviewedKeyPaths+": tifaSwitch") {
		t.Errorf("the build prints:\n%s", printed)
	}
	if got := evalResult(t, code); !strings.HasSuffix(got, "\n1") {
		t.Errorf("the switch gives %q, want 1", got[strings.LastIndex(got, "\n")+1:])
	}
}

// guardedSwitch finds a switch with a Set check in a minified bundle.
var guardedSwitch = regexp.MustCompile(`if\(\w+\.has\(([\w$]+)\)\)switch\(([\w$]+)\)`)

// stringsPage serializes with seroval each UTF-16 code unit alone, twice and between two letters,
// many of them at the end of 63 code units, surrogate pairs, lone surrogates and every character seroval
// escapes, as values and as keys. Each serialization goes on a line of its own, with each
// surrogate written as \u and its code, since a lone one does not come out of beastjs as it is.
const stringsPage = "import './host'\n" +
	"import { serialize } from 'seroval'\n" +
	"const strings: string[] = []\n" +
	"for (let c = 0; c < 0x10000; c++) {\n" +
	"  const s = String.fromCharCode(c)\n" +
	"  strings.push(s, s + s, 'a' + s + 'b')\n" +
	"  if (c < 0x800 || c % 64 === 0) strings.push(s.padStart(63, 'x'))\n" +
	"}\n" +
	"strings.push('🙂', 'a🙂', '🙂🙂', '\\ud83d', '\\ude42\\ud83d', 'x\\udc00y', '\"\\\\\\n\\r\\b\\t\\f<\\u2028\\u2029\\x00\\x0b\\x1f</script>')\n" +
	"for (let n = 0; n < 70; n++) strings.push('ab<\"'.repeat(n).slice(0, n), 'é'.repeat(n))\n" +
	"const lines: string[] = []\n" +
	"for (let i = 0; i < strings.length; i += 4096) {\n" +
	"  const chunk = strings.slice(i, i + 4096)\n" +
	"  lines.push(serialize(chunk), serialize(Object.fromEntries(chunk.map((s, k) => [s, k]))))\n" +
	"}\n" +
	"globalThis.result = lines.join('\\n').replace(/[\\ud800-\\udfff]/g, (c) => '\\\\u' + c.charCodeAt(0).toString(16))\n"

// seroval escapes a string shorter than 64 code units one character at a time, and the tifa
// plugin makes it use JSON.stringify from 2 on, which gives the same text.
func TestSSRSerializesShortStringsWithJSON(t *testing.T) {
	root := copyTestdata(t, "ssr", true)
	writeTree(t, root, map[string]string{"strings.tsx": stringsPage})
	code, printed := buildPrinting(t, root, "strings.tsx")
	if !serializesShortStrings(code) {
		t.Error("the bundle does not serialize strings of 2 code units with JSON.stringify")
	}
	if strings.Contains(printed, "seroval") {
		t.Errorf("the build prints:\n%s", printed)
	}
	short := evalResult(t, code)
	for _, want := range []string{`"a\x3Cb"`, `"\"\""`, `"\u2028\u2028"`, `"\ud83d"`} {
		if !strings.Contains(short, want) {
			t.Errorf("the serializations have no %s", want)
		}
	}
	changed := withChangedPackage(t, "seroval", filepath.Join("dist", "index.js"), func(source string) string {
		const length = "const MIN_JSON_STRINGIFY_LENGTH = 64;"
		if strings.Count(source, length) != 1 {
			t.Fatalf("seroval does not have %q once", length)
		}
		return strings.Replace(source, length, "const MIN_JSON_STRINGIFY_LENGTH = 32 * 2;", 1)
	})
	writeTree(t, changed, map[string]string{"strings.tsx": stringsPage})
	code, printed = buildPrinting(t, changed, "strings.tsx")
	if serializesShortStrings(code) {
		t.Error("the bundle of a seroval the plugin does not know serializes strings of 2 code units with JSON.stringify")
	}
	if !strings.Contains(printed, "seroval 1.6.9 at ") || !strings.Contains(printed, "escapes strings shorter than 64") {
		t.Errorf("the build prints:\n%s", printed)
	}
	got := strings.Split(evalResult(t, code), "\n")
	want := strings.Split(short, "\n")
	if len(got) != len(want) {
		t.Fatalf("%d serializations without the change, %d with it", len(got), len(want))
	}
	for i := range got {
		if got[i] != want[i] {
			t.Errorf("serialization %d is otherwise without the change", i)
		}
	}
}

// The tifa plugin changes seroval's code in whichever file of the package the bundle loads it
// from: here the main file is the one of the dev folder.
func TestSSRChangesSerovalInAnotherFile(t *testing.T) {
	moved := withChangedPackage(t, "seroval", "package.json", func(source string) string {
		for _, field := range []string{`"import": "./dist/index.js"`, `"default": "./dist/index.js"`} {
			if strings.Count(source, field) != 1 {
				t.Fatalf("the package.json of seroval does not have %s once", field)
			}
			source = strings.Replace(source, field, strings.Replace(field, "dist/", "dist/dev/", 1), 1)
		}
		return source
	})
	writeTree(t, moved, map[string]string{"short.ts": "import { serialize } from 'seroval'\nglobalThis.result = serialize(['ab', 'a<b'])\n"})
	code, printed := buildPrinting(t, moved, "short.ts")
	if !serializesShortStrings(code) {
		t.Error("the bundle does not serialize strings of 2 code units with JSON.stringify")
	}
	if strings.Contains(printed, "seroval") {
		t.Errorf("the build prints:\n%s", printed)
	}
	if got := evalResult(t, code); got != `["ab","a\x3Cb"]` {
		t.Errorf("result = %s", got)
	}
}

// When no file of seroval that the bundle loads has parseObject or parseObjectAsync, the build
// says so once for the package.
func TestSSRWarnsWhenSerovalHasNoParseObject(t *testing.T) {
	renamed := withChangedPackage(t, "seroval", filepath.Join("dist", "index.js"), func(source string) string {
		if !strings.Contains(source, "\nfunction parseObject(") || !strings.Contains(source, "\nasync function parseObjectAsync(") {
			t.Fatal("seroval has no parseObject or no parseObjectAsync")
		}
		return strings.ReplaceAll(source, "parseObject", "parseThing")
	})
	writeTree(t, renamed, map[string]string{"arrays.ts": arraysPage})
	code, printed := buildPrinting(t, renamed, "arrays.ts")
	if !strings.Contains(printed, "seroval 1.6.9 at ") || !strings.Contains(printed, "has parseObject or parseObjectAsync") || !strings.Contains(printed, "takes an array as an array") || strings.Contains(printed, "escapes strings shorter than 64") {
		t.Errorf("the build prints:\n%s", printed)
	}
	if n := strings.Count(printed, notRecognized); n != 1 {
		t.Errorf("the build prints %d warnings of a rewrite it does not recognize:\n%s", n, printed)
	}
	if l := strings.Split(evalResult(t, code), "\n")[0]; !strings.Contains(l, "{a:") {
		t.Errorf("a seroval the plugin does not know writes the array as JSON text: %s", l)
	}
}

// arraysPage serializes values with seroval and a plugin that writes the arrays and objects it
// marks as JSON text, as the tifa.data adapter does, in seroval's three ways: at once, async and
// as a stream, which TanStack Router takes. Each serialization goes on a line with the value its
// code gives back, written with JSON.stringify, which tells an array from an object.
const arraysPage = "import './host'\n" +
	"import { createPlugin, crossSerializeStream, serialize, serializeAsync } from 'seroval'\n" +
	"const marked = new WeakSet<object>()\n" +
	"const mark = <T extends object>(value: T) => (marked.add(value), value)\n" +
	"const asJSON = createPlugin<object, { text: any }>({\n" +
	"  tag: 'test.json',\n" +
	"  test: (value) => typeof value === 'object' && value !== null && marked.has(value),\n" +
	"  parse: {\n" +
	"    sync: (value, ctx) => ({ text: ctx.parse(JSON.stringify(value)) }),\n" +
	"    async: async (value, ctx) => ({ text: await ctx.parse(JSON.stringify(value)) }),\n" +
	"    stream: (value, ctx) => ({ text: ctx.parse(JSON.stringify(value)) }),\n" +
	"  },\n" +
	"  serialize: (node, ctx) => 'JSON.parse(' + ctx.serialize(node.text) + ')',\n" +
	"  deserialize: (node, ctx) => JSON.parse(ctx.deserialize(node.text) as string),\n" +
	"})\n" +
	"const values = [\n" +
	"  mark([1, [2, [], null], null, [], { a: [] }]),\n" +
	"  mark([]),\n" +
	"  { list: mark(['n', [[]]]), empty: mark([]), plain: [3, [], { b: [null] }] },\n" +
	"]\n" +
	"const lines: string[] = []\n" +
	"const line = (way: string, code: string) => lines.push(way + ' ' + code + ' ' + JSON.stringify((0, eval)(code)))\n" +
	"const run = async () => {\n" +
	"  for (const value of values) {\n" +
	"    line('sync', serialize(value, { plugins: [asJSON] }))\n" +
	"    line('async', await serializeAsync(value, { plugins: [asJSON] }))\n" +
	"    let code = ''\n" +
	"    crossSerializeStream(value, { plugins: [asJSON], onSerialize: (part) => (code += part), onError: (e) => { throw e } })\n" +
	"    ;(globalThis as any).$R = []\n" +
	"    line('stream', code)\n" +
	"  }\n" +
	"  globalThis.result = lines.join('\\n')\n" +
	"}\n" +
	"run().catch((e) => (globalThis.result = 'error ' + e))\n"

// plainArray finds the array of arraysPage that has no mark in seroval's own form, with or without
// a reference.
var plainArray = regexp.MustCompile(`plain:(\$R\[\d+\]=)?\[3,`)

// seroval tries its plugins on an object, but takes an array as an array before it asks them.
// The tifa plugin makes it ask them for arrays too, so the data of a page that is an array goes
// through the tifa.data adapter as its JSON text. Arrays the plugins do not take stay as they were.
func TestSSRSerializesArraysWithPlugins(t *testing.T) {
	root := copyTestdata(t, "ssr", true)
	writeTree(t, root, map[string]string{"arrays.ts": arraysPage})
	code, printed := buildPrinting(t, root, "arrays.ts")
	if strings.Contains(printed, "seroval") {
		t.Errorf("the build prints:\n%s", printed)
	}
	values := []string{`[1,[2,[],null],null,[],{"a":[]}]`, `[]`, `{"list":["n",[[]]],"empty":[],"plain":[3,[],{"b":[null]}]}`}
	lines := strings.Split(evalResult(t, code), "\n")
	if len(lines) != 3*len(values) {
		t.Fatalf("%d serializations:\n%s", len(lines), strings.Join(lines, "\n"))
	}
	for i, l := range lines {
		value := values[i/3]
		if !strings.HasSuffix(l, " "+value) {
			t.Errorf("serialization %d does not give back %s: %s", i, value, l)
		}
		// The marked arrays are JSON text, the plain one keeps seroval's own form.
		switch i / 3 {
		case 0:
			if !strings.Contains(l, `JSON.parse("[1,[2,[],null],null,[],{\"a\":[]}]")`) || strings.Contains(l, "{a:") {
				t.Errorf("serialization %d does not write the array as JSON text: %s", i, l)
			}
		case 1:
			if !strings.Contains(l, `JSON.parse("[]")`) {
				t.Errorf("serialization %d does not write the empty array as JSON text: %s", i, l)
			}
		case 2:
			if !strings.Contains(l, `JSON.parse("[\"n\",[[]]]")`) || !strings.Contains(l, `JSON.parse("[]")`) || !plainArray.MatchString(l) {
				t.Errorf("serialization %d does not write the marked arrays alone as JSON text: %s", i, l)
			}
		}
	}

	// A seroval with either first line in a form the plugin does not know keeps both, so it takes
	// arrays as arrays in each of its ways of writing, and the build names the function.
	for _, c := range []struct{ name, check, changed string }{
		{"parseObject", "\tif (Array.isArray(current)) return parseArray(ctx, depth, id, current);\n", "\tif (Array.isArray(current)) { return parseArray(ctx, depth, id, current); }\n"},
		{"parseObjectAsync", "\tif (Array.isArray(current)) return parseArray$1(ctx, depth, id, current);\n", "\tif (Array.isArray(current)) { return parseArray$1(ctx, depth, id, current); }\n"},
	} {
		changed := withChangedPackage(t, "seroval", filepath.Join("dist", "index.js"), func(source string) string {
			if strings.Count(source, c.check) != 1 {
				t.Fatalf("seroval does not have %q once", c.check)
			}
			return strings.Replace(source, c.check, c.changed, 1)
		})
		writeTree(t, changed, map[string]string{"arrays.ts": arraysPage})
		code, printed = buildPrinting(t, changed, "arrays.ts")
		if !strings.Contains(printed, "seroval 1.6.9: ") || !strings.Contains(printed, "has no "+c.name+" in the form") || !strings.Contains(printed, "takes an array as an array") {
			t.Errorf("%s: the build prints:\n%s", c.name, printed)
		}
		lines = strings.Split(evalResult(t, code), "\n")
		for i, l := range lines {
			if !strings.HasSuffix(l, " "+values[i/3]) {
				t.Errorf("%s: serialization %d does not give back %s: %s", c.name, i, values[i/3], l)
			}
			if i/3 == 0 && !strings.Contains(l, "{a:") {
				t.Errorf("%s: serialization %d of a seroval the plugin does not know writes the array as JSON text: %s", c.name, i, l)
			}
		}
	}
}

// From 1.7.0 seroval passes the plugins it asks to parsePlugin, the ones for plain objects or the
// others. The tifa plugin knows that form too, and asks the others for arrays. The test gives the
// seroval of testdata the lines of 1.7, the function they call, and parsePlugin functions that ask
// only the plugins they are passed, as in 1.7.
func TestSSRSerializesArraysWithPluginsInSeroval17(t *testing.T) {
	changed := withChangedPackage(t, "seroval", filepath.Join("dist", "index.js"), func(source string) string {
		for _, c := range [][2]string{
			{"\tconst parsed = parsePlugin(ctx, depth, id, current);\n", "\tconst parsed = parsePlugin(ctx, depth, id, current, getObjectPlugins(ctx.base, current, currentClass));\n"},
			{"\tconst parsed = await parsePlugin$1(ctx, depth, id, current);\n", "\tconst parsed = await parsePlugin$1(ctx, depth, id, current, getObjectPlugins(ctx.base, current, currentClass));\n"},
			{"function parsePlugin(ctx, depth, id, current) {\n\tconst currentPlugins = ctx.base.plugins;\n", "function parsePlugin(ctx, depth, id, current, currentPlugins) {\n"},
			{"async function parsePlugin$1(ctx, depth, id, current) {\n\tconst currentPlugins = ctx.base.plugins;\n", "async function parsePlugin$1(ctx, depth, id, current, currentPlugins) {\n"},
		} {
			if strings.Count(source, c[0]) != 1 {
				t.Fatalf("seroval does not have %q once", c[0])
			}
			source = strings.Replace(source, c[0], c[1], 1)
		}
		return source + "function getObjectPlugins(ctx) {\n\treturn ctx.plugins;\n}\n"
	})
	writeTree(t, changed, map[string]string{"arrays.ts": arraysPage})
	code, printed := buildPrinting(t, changed, "arrays.ts")
	if strings.Contains(printed, "seroval") {
		t.Errorf("the build prints:\n%s", printed)
	}
	values := []string{`[1,[2,[],null],null,[],{"a":[]}]`, `[]`, `{"list":["n",[[]]],"empty":[],"plain":[3,[],{"b":[null]}]}`}
	lines := strings.Split(evalResult(t, code), "\n")
	if len(lines) != 3*len(values) {
		t.Fatalf("%d serializations:\n%s", len(lines), strings.Join(lines, "\n"))
	}
	for i, l := range lines {
		if !strings.HasSuffix(l, " "+values[i/3]) {
			t.Errorf("serialization %d does not give back %s: %s", i, values[i/3], l)
		}
		if i/3 == 0 && !strings.Contains(l, `JSON.parse("[1,[2,[],null],null,[],{\"a\":[]}]")`) {
			t.Errorf("serialization %d does not write the array as JSON text: %s", i, l)
		}
	}
}

// withSeroval returns a copy of testdata/ssr whose seroval is the version the tests keep under
// alias, with the one module file of its dist folder that holds text changed by change.
func withSeroval(t *testing.T, alias, text string, change func(string) string) string {
	t.Helper()
	root := withChangedPackage(t, "seroval", "package.json", func(source string) string { return source })
	target := filepath.Join(root, "node_modules", "seroval")
	if err := os.RemoveAll(target); err != nil {
		t.Fatal(err)
	}
	real, err := filepath.EvalSymlinks(filepath.Join(testModules(t), alias))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(target, os.DirFS(real)); err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob(filepath.Join(target, "dist", "*.js"))
	if err != nil {
		t.Fatal(err)
	}
	found := ""
	for _, file := range files {
		source, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Count(string(source), text) != 1 {
			continue
		}
		if found != "" {
			t.Fatalf("%s and %s of %s both have %q", found, file, alias, text)
		}
		found = file
		if err := os.WriteFile(file, []byte(change(string(source))), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if found == "" {
		t.Fatalf("no file in dist of %s has %q once", alias, text)
	}
	return root
}

// seroval 1.8 keeps its code in files beside its main file: the length from which it takes
// JSON.stringify in one, parseObject and parseObjectAsync in another. The tifa plugin changes
// them there as it does in the one file of older versions, and warns in the same words when a
// file has the code in a form it does not know.
func TestSSRChangesSeroval18(t *testing.T) {
	const length = "const MIN_JSON_STRINGIFY_LENGTH = 64;"
	const check = "\tif (Array.isArray(current)) return parseArray(ctx, depth, id, current);\n"
	same := func(source string) string { return source }
	root := withSeroval(t, "seroval-1-8-1", length, same)
	writeTree(t, root, map[string]string{"strings.tsx": stringsPage, "arrays.ts": arraysPage})
	code, printed := buildPrinting(t, root, "strings.tsx")
	if !serializesShortStrings(code) {
		t.Error("the bundle does not serialize strings of 2 code units with JSON.stringify")
	}
	if strings.Contains(printed, "seroval") {
		t.Errorf("the build prints:\n%s", printed)
	}
	short := evalResult(t, code)
	for _, want := range []string{`"a\x3Cb"`, `"\"\""`, `"\u2028\u2028"`, `"\ud83d"`} {
		if !strings.Contains(short, want) {
			t.Errorf("the serializations have no %s", want)
		}
	}
	code, printed = buildPrinting(t, root, "arrays.ts")
	if strings.Contains(printed, "seroval") {
		t.Errorf("the build prints:\n%s", printed)
	}
	values := []string{`[1,[2,[],null],null,[],{"a":[]}]`, `[]`, `{"list":["n",[[]]],"empty":[],"plain":[3,[],{"b":[null]}]}`}
	lines := strings.Split(evalResult(t, code), "\n")
	if len(lines) != 3*len(values) {
		t.Fatalf("%d serializations:\n%s", len(lines), strings.Join(lines, "\n"))
	}
	for i, l := range lines {
		if !strings.HasSuffix(l, " "+values[i/3]) {
			t.Errorf("serialization %d does not give back %s: %s", i, values[i/3], l)
		}
		if i/3 == 0 && !strings.Contains(l, `JSON.parse("[1,[2,[],null],null,[],{\"a\":[]}]")`) {
			t.Errorf("serialization %d does not write the array as JSON text: %s", i, l)
		}
		if i/3 == 2 && !plainArray.MatchString(l) {
			t.Errorf("serialization %d does not keep the plain array in seroval's form: %s", i, l)
		}
	}

	// A length in another form stays, the build says so, and the strings come out the same.
	changed := withSeroval(t, "seroval-1-8-1", length, func(source string) string {
		return strings.Replace(source, length, "const MIN_JSON_STRINGIFY_LENGTH = 32 * 2;", 1)
	})
	writeTree(t, changed, map[string]string{"strings.tsx": stringsPage})
	code, printed = buildPrinting(t, changed, "strings.tsx")
	if serializesShortStrings(code) {
		t.Error("the bundle of a seroval the plugin does not know serializes strings of 2 code units with JSON.stringify")
	}
	if !strings.Contains(printed, "seroval 1.8.1") || !strings.Contains(printed, "escapes strings shorter than 64") || strings.Contains(printed, "takes an array as an array") {
		t.Errorf("the build prints:\n%s", printed)
	}
	if got := evalResult(t, code); got != short {
		t.Error("the serializations are otherwise without the change")
	}

	// A first line of parseObject in another form keeps arrays as they were, and the build names it.
	changed = withSeroval(t, "seroval-1-8-1", check, func(source string) string {
		return strings.Replace(source, check, "\tif (Array.isArray(current)) { return parseArray(ctx, depth, id, current); }\n", 1)
	})
	writeTree(t, changed, map[string]string{"arrays.ts": arraysPage})
	code, printed = buildPrinting(t, changed, "arrays.ts")
	if !strings.Contains(printed, "seroval 1.8.1: ") || !strings.Contains(printed, "has no parseObject in the form") || !strings.Contains(printed, "takes an array as an array") || strings.Contains(printed, "escapes strings shorter than 64") {
		t.Errorf("the build prints:\n%s", printed)
	}
	for i, l := range strings.Split(evalResult(t, code), "\n") {
		if !strings.HasSuffix(l, " "+values[i/3]) {
			t.Errorf("serialization %d does not give back %s: %s", i, values[i/3], l)
		}
		if i/3 == 0 && !strings.Contains(l, "{a:") {
			t.Errorf("serialization %d of a seroval the plugin does not know writes the array as JSON text: %s", i, l)
		}
	}
}

// serializesShortStrings reports whether seroval in a minified bundle serializes a string with
// JSON.stringify from a length of 2, which the minifier writes as a number or a variable. Up to
// 1.6 seroval returns what JSON.stringify gives, from 1.7 it keeps it in a variable first.
func serializesShortStrings(code string) bool {
	m := regexp.MustCompile(`\.length>=([\w$]+)&&!\w+\.test\(\w+\)\)(?:return |\{let \w+=)JSON\.stringify`).FindStringSubmatch(code)
	if m == nil {
		return false
	}
	return m[1] == "2" || regexp.MustCompile(`[,;{(\s]`+regexp.QuoteMeta(m[1])+`=2[,;]`).MatchString(code)
}

// withReactDOM returns a copy of testdata/ssr whose react-dom is a copy of the test's, with old
// replaced by new in its string renderer. The other packages are the test's.
func withReactDOM(t *testing.T, old, new string) string {
	t.Helper()
	return withChangedReactDOM(t, func(source string) string {
		if strings.Count(source, old) != 1 {
			t.Fatalf("the string renderer of React DOM does not have %q once", old)
		}
		return strings.Replace(source, old, new, 1)
	})
}

// withChangedReactDOM returns a copy of testdata/ssr whose react-dom is a copy of the test's,
// with its string renderer changed by change. The other packages are the test's.
func withChangedReactDOM(t *testing.T, change func(string) string) string {
	t.Helper()
	return withChangedPackage(t, "react-dom", filepath.Join("cjs", "react-dom-server-legacy.browser.production.js"), change)
}

// withChangedPackage returns a copy of testdata/ssr whose package name is a copy of the test's,
// with its file changed by change. The other packages are the test's, but for those of the scope
// of a scoped name.
func withChangedPackage(t *testing.T, name, file string, change func(string) string) string {
	t.Helper()
	copied := copyTestdata(t, "ssr", false)
	modules := testModules(t)
	entries, err := os.ReadDir(modules)
	if err != nil {
		t.Fatal(err)
	}
	scope, _, scoped := strings.Cut(name, "/")
	for _, e := range entries {
		if e.Name() == name || scoped && e.Name() == scope || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		real, err := filepath.EvalSymlinks(filepath.Join(modules, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(copied, "node_modules"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(real, filepath.Join(copied, "node_modules", e.Name())); err != nil {
			t.Fatal(err)
		}
	}
	real, err := filepath.EvalSymlinks(filepath.Join(modules, name))
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(copied, "node_modules", name)
	if base := filepath.Base(real); base != filepath.Base(name) {
		// An alias such as lucide-react-1-90-0: the plugin knows a package by the name in the path
		// of its files, so the copy keeps the name of the package and the alias links to it.
		target = filepath.Join(copied, "node_modules", ".aliased", base)
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(copied, "node_modules", name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(target, os.DirFS(real)); err != nil {
		t.Fatal(err)
	}
	// The packages next to the real folder are its own dependencies, such as the
	// use-sync-external-store of react-i18next, which the test's top level does not list.
	deps := filepath.Dir(real)
	if scoped {
		// The others of its scope sit in the folder of the scope.
		members, err := os.ReadDir(deps)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range members {
			link := filepath.Join(copied, "node_modules", scope, e.Name())
			if _, err := os.Lstat(link); err == nil {
				continue
			}
			dep, err := filepath.EvalSymlinks(filepath.Join(deps, e.Name()))
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(dep, link); err != nil {
				t.Fatal(err)
			}
		}
		deps = filepath.Dir(deps)
	}
	siblings, err := os.ReadDir(deps)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range siblings {
		link := filepath.Join(copied, "node_modules", e.Name())
		if e.Name() == name || e.Name() == scope || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if _, err := os.Lstat(link); err == nil {
			continue
		}
		dep, err := filepath.EvalSymlinks(filepath.Join(deps, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(dep, link); err != nil {
			t.Fatal(err)
		}
	}
	changed := filepath.Join(target, file)
	source, err := os.ReadFile(changed)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(changed, []byte(change(string(source))), 0o644); err != nil {
		t.Fatal(err)
	}
	return copied
}

// emotion takes the hash of @emotion/hash of every style it serializes, and the tifa plugin makes
// murmur2 ask __tifa_murmur2__ first, which ssr.Load defines to hash strings in the engine. murmur2 hashes
// in JavaScript when __tifa_murmur2__ is not there or gives undefined, and when the plugin does not
// know the murmur2 of the package.
func TestSSRHashesEmotionStylesInTheEngine(t *testing.T) {
	const page = "import hash from '@emotion/hash'\n" +
		"const styles = ['', 'go', 'color:red;', 'x'.repeat(4099)]\n" +
		"const before = styles.map(hash)\n" +
		"globalThis.__tifa_murmur2__ = (s) => (s === 'go' ? 'go!' : void 0)\n" +
		"globalThis.result = before.concat(styles.map(hash)).join(' ')\n"
	root := copyTestdata(t, "ssr", true)
	writeTree(t, root, map[string]string{"hash.ts": page})
	code, printed := buildPrinting(t, root, "hash.ts")
	if strings.Contains(printed, "emotion") {
		t.Errorf("the build prints:\n%s", printed)
	}
	hashed := strings.Fields(evalResult(t, code))
	changed := withChangedPackage(t, "@emotion/hash", filepath.Join("dist", "emotion-hash.esm.js"), func(source string) string {
		const mix = "h ^= h >>> 13;"
		if strings.Count(source, mix) != 1 {
			t.Fatalf("@emotion/hash does not have %q once", mix)
		}
		return strings.Replace(source, mix, "h = h ^ h >>> 13;", 1)
	})
	writeTree(t, changed, map[string]string{"hash.ts": page})
	code, printed = buildPrinting(t, changed, "hash.ts")
	if !strings.Contains(printed, "@emotion/hash 0.9.2: ") || !strings.Contains(printed, "has no murmur2 the tifa plugin knows") {
		t.Errorf("the build prints:\n%s", printed)
	}
	inJS := strings.Fields(evalResult(t, code))
	if len(hashed) != 8 || len(inJS) != 8 {
		t.Fatalf("hashes %q with the change, %q without it", hashed, inJS)
	}
	for i, want := range append(inJS[:4:4], inJS[4], "go!", inJS[6], inJS[7]) {
		if hashed[i] != want {
			t.Errorf("hash %d is %q, want %q", i, hashed[i], want)
		}
	}
}

// The trimmed server entry of React DOM keeps every export of the one it replaces, and adds the
// prerenderToString of the plugin.
func TestSSRTrimmedReactKeepsEveryPublicExport(t *testing.T) {
	root := copyTestdata(t, "ssr", true)
	const want = "prerenderToString,renderToReadableStream,renderToStaticMarkup,renderToString,resume,version"
	for _, entry := range []string{"exports-namespace.ts", "exports-default.ts"} {
		code, _ := buildScript(t, root, entry)
		if got := evalResult(t, code); got != want {
			t.Errorf("%s: exports %q, want %q", entry, got, want)
		}
	}
}

func TestSSRRejectsNodeAPIsInPageCode(t *testing.T) {
	root := copyTestdata(t, "ssr", false)
	for _, entry := range []string{"node-prefixed.ts", "node-bare.ts"} {
		_, _, err := script(testdata(t), root, entry, io.Discard)
		if err == nil || !strings.Contains(err.Error(), "Node APIs are not supported in page code") {
			t.Errorf("%s: err = %v, want Node API rejection", entry, err)
		}
	}
}

// A dependency that still loads a Node module in the bundle gets a warning at the place it does,
// with its package, and one that imports a Node module gets a warning with the module and its
// package. The build goes on: the module may never be used on the server. A require that a typeof require test guards gets none: beastjs
// takes the other branch.
func TestSSRWarnsOfNodeAPIsLeftInDependencies(t *testing.T) {
	root := copyTestdata(t, "ssr", false)
	writeTree(t, root, map[string]string{
		"node_modules/uses-fs/package.json":    `{"name":"uses-fs","main":"index.js"}`,
		"node_modules/uses-fs/index.js":        `const fs = require('fs'); module.exports = (p) => fs.readFileSync(p)`,
		"node_modules/esm-fs/package.json":     `{"name":"esm-fs","type":"module","main":"index.js"}`,
		"node_modules/esm-fs/index.js":         "import { readFileSync } from 'node:fs'\nexport const read = (p) => readFileSync(p)\n",
		"esm-fs.ts":                            "import { read } from 'esm-fs'\nglobalThis.result = String(read)\n",
		"node_modules/guarded-fs/package.json": `{"name":"guarded-fs","main":"index.js"}`,
		"node_modules/guarded-fs/index.js": "module.exports = function (name) {\n" +
			"  return typeof require === 'function' ? require('fs').existsSync(name) : 'safe'\n}\n",
		"guarded-fs.ts": "import exists from 'guarded-fs'\nglobalThis.result = exists('x')\n",
	})
	want := filepath.Join("node_modules", "uses-fs", "index.js") + `:1:12 (uses-fs): require("fs") loads a Node module`
	if _, got := buildPrinting(t, root, "uses-fs.ts"); !strings.Contains(got, want) {
		t.Errorf("uses-fs.ts: the build prints:\n%s\nwant %s", got, want)
	}
	if _, got := buildPrinting(t, root, "esm-fs.ts"); !strings.Contains(got, "stand-ins that throw when a render uses them") ||
		!strings.Contains(got, `"node:fs", imported by esm-fs`) {
		t.Errorf("esm-fs.ts: the build prints:\n%s\nwant the import of node:fs", got)
	}
	code, got := buildPrinting(t, root, "guarded-fs.ts")
	if strings.Contains(got, "guarded-fs") {
		t.Errorf("guarded-fs.ts: the build prints:\n%s", got)
	}
	if got := evalResult(t, code); got != "safe" {
		t.Errorf("guarded require('fs') gives %q", got)
	}
}

// nodePool builds a dev app whose .tifa/server.ts and vendor packages are files, and starts a pool of
// one VM on its SSR bundle, as the server does.
func nodePool(t *testing.T, files map[string]string) (*ssr.Pool, string, error) {
	t.Helper()
	root := devApp(t)
	writeTree(t, root, files)
	var output strings.Builder
	n := NewNode(root, &output)
	if _, err := App(n, root, filepath.Join(root, "public"), nil, true, nil); err != nil {
		t.Fatal(err)
	}
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}
	dist := filepath.Join(root, ".tifa", "dist")
	code, err := os.ReadFile(filepath.Join(dist, "ssr.js"))
	if err != nil {
		t.Fatal(err)
	}
	sourceMap, err := os.ReadFile(filepath.Join(dist, "ssr.js.map"))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := ssr.NewPool(string(code), sourceMap, config.SSR{VMs: 1, VMMemory: 64 << 20, VMStackDepth: config.Default().SSR.VMStackDepth, Timeout: 5 * time.Second, QueueLimit: 32, WaitTimeout: time.Second}, false)
	if err == nil {
		t.Cleanup(func() { pool.Close() })
	}
	return pool, output.String(), err
}

// esmFS imports two Node modules and uses them only when read is called.
var esmFS = map[string]string{
	"vendor/node_modules/esm-fs/package.json": `{"name":"esm-fs","type":"module","main":"index.js"}`,
	"vendor/node_modules/esm-fs/index.js": "import { readFileSync } from 'node:fs'\nimport * as path from 'node:path'\n" +
		"export const read = (p) => readFileSync(path.join('a', p))\n",
}

// A package may import a Node module it uses only on Node, and a module only an import() reaches,
// which then runs only when that import runs. beastjs has no Node modules, and the bundle loads and
// renders as long as no render uses one: an import of a Node module gives exports that throw only
// when they are used. The build still names the Node modules that stay in the bundle.
func TestSSRLoadsAPackageThatImportsANodeModuleItDoesNotUse(t *testing.T) {
	files := map[string]string{
		"vendor/node_modules/lazy-node/package.json": `{"name":"lazy-node","type":"module","main":"index.js"}`,
		"vendor/node_modules/lazy-node/index.js": "export const name = 'lazy-node'\n" +
			"export async function digest(text) {\n  const { hash } = await import('./server.js')\n  return hash(text)\n}\n",
		// As fumadocs-core/server does with node:async_hooks, the module makes an object of a
		// Node module as it runs.
		"vendor/node_modules/lazy-node/server.js": "import { createHash } from 'node:crypto'\n" +
			"const sha = createHash('sha256')\nexport const hash = (text) => sha.update(text).digest('hex')\n",
		".tifa/server.ts": "import './runtime/host.js'\nimport { name, digest } from '../vendor/node_modules/lazy-node/index.js'\n" +
			"import { read } from '../vendor/node_modules/esm-fs/index.js'\n" +
			"Object.assign(globalThis, { digest, read });\n" +
			"(globalThis as any).startRender = () => { (globalThis as any).renderResult = '<p>' + name + '</p>' }\n",
	}
	for name, content := range esmFS {
		files[name] = content
	}
	pool, output, err := nodePool(t, files)
	if err != nil {
		t.Fatalf("prewarm: %v", err)
	}
	if html, err := pool.Render(t.Context(), ssr.Input{URL: "/"}); err != nil || html != "<p>lazy-node</p>" {
		t.Errorf("render = %q, %v", html, err)
	}
	for _, want := range []string{`"node:fs"`, `"node:path"`, "esm-fs", `"node:crypto"`, "lazy-node"} {
		if !strings.Contains(output, want) {
			t.Errorf("the build prints:\n%s\nwant %s named", output, want)
		}
	}
}

// A render that uses an export of a Node module fails with the module, the package that imports
// it, the place of the use in the package, and what to do about it.
func TestSSRRenderNamesTheNodeModuleItUses(t *testing.T) {
	files := map[string]string{".tifa/server.ts": "import './runtime/host.js'\nimport { read } from '../vendor/node_modules/esm-fs/index.js'\n" +
		"(globalThis as any).startRender = () => {\n  try {\n    (globalThis as any).renderResult = String(read('x'))\n  } catch (e: any) {\n" +
		"    (globalThis as any).renderResult = JSON.stringify({ error: e.name + ': ' + e.message + '\\n' + e.stack })\n  }\n}\n"}
	for name, content := range esmFS {
		files[name] = content
	}
	pool, _, err := nodePool(t, files)
	if err != nil {
		t.Fatalf("prewarm: %v", err)
	}
	_, err = pool.Render(t.Context(), ssr.Input{URL: "/"})
	if err == nil || !strings.Contains(err.Error(), `Node module "node:path", imported by esm-fs`) ||
		!strings.Contains(err.Error(), "vendor/node_modules/esm-fs/index.js:3:") ||
		!strings.Contains(err.Error(), "call it from a useEffect") {
		t.Errorf("err = %v, want the Node module, its package, the place and the advice", err)
	}
}

// A package that uses a Node module as the bundle loads fails as the server prewarms its VMs, and
// the error names the module, the package that imports it and the place.
func TestSSRPrewarmNamesTheNodeModuleTheBundleUses(t *testing.T) {
	_, _, err := nodePool(t, map[string]string{
		"vendor/node_modules/esm-fs/package.json": `{"name":"esm-fs","type":"module","main":"index.js"}`,
		"vendor/node_modules/esm-fs/index.js": "import { readFileSync } from 'node:fs'\n" +
			"export const config = String(readFileSync('config.json'))\n",
		".tifa/server.ts": "import './runtime/host.js'\nimport { config } from '../vendor/node_modules/esm-fs/index.js'\n" +
			"(globalThis as any).startRender = () => { (globalThis as any).renderResult = config }\n",
	})
	if err == nil || !strings.Contains(err.Error(), `Node module "node:fs", imported by esm-fs`) ||
		!strings.Contains(err.Error(), "vendor/node_modules/esm-fs/index.js:2:") ||
		!strings.Contains(err.Error(), "moving the call into a useEffect does not help") {
		t.Errorf("err = %v, want the Node module, its package, the place and the advice", err)
	}
}

// A package may import a name the Node that runs the build does not have, such as an API of a newer
// Node. The bundle builds and loads as it did when it kept the import, and the name throws when used.
func TestSSRBuildsAnImportOfANameNodeDoesNotHave(t *testing.T) {
	pool, _, err := nodePool(t, map[string]string{
		"vendor/node_modules/new-node/package.json": `{"name":"new-node","type":"module","main":"index.js"}`,
		"vendor/node_modules/new-node/index.js":     "import { readFileFuture } from 'node:fs'\nexport const read = (p) => readFileFuture(p)\n",
		".tifa/server.ts": "import './runtime/host.js'\nimport { read } from '../vendor/node_modules/new-node/index.js'\n" +
			"(globalThis as any).startRender = () => { (globalThis as any).renderResult = '<p>' + typeof read + '</p>' }\n",
	})
	if err != nil {
		t.Fatalf("prewarm: %v", err)
	}
	if got, err := pool.Render(t.Context(), ssr.Input{URL: "/"}); err != nil || got != "<p>function</p>" {
		t.Errorf("render = %q, %v", got, err)
	}
}

// The SSR bundle is an ES module, so its code is strict mode code. rolldown parses a CommonJS
// file as a script and keeps code only sloppy mode allows, a with statement here. The build
// compiles the bundle as the server would, so such a dependency fails the build with its place,
// and not the start of the server. The build does not run the bundle: code that fails as it
// runs, as a require of a Node module does, builds (see the test above).
func TestSSRBuildFailsOnCodeOnlySloppyModeAllows(t *testing.T) {
	root := devApp(t)
	writeTree(t, root, map[string]string{
		"vendor/node_modules/old/package.json": `{"name":"old","main":"index.cjs"}`,
		"vendor/node_modules/old/index.cjs":    "module.exports = function (o) {\n  with (o) {\n    return x\n  }\n}\n",
		".tifa/server.ts": "import './runtime/host.js'\nimport old from '../vendor/node_modules/old/index.cjs'\n" +
			"(globalThis as any).startRender = () => { (globalThis as any).renderResult = String(old({ x: 1 })) }\n",
	})
	n := NewNode(root, io.Discard)
	defer n.Close()
	_, err := App(n, root, filepath.Join(root, "public"), nil, true, nil)
	want := "vendor/node_modules/old/index.cjs:2:"
	if err == nil || !strings.Contains(err.Error(), "SyntaxError: invalid keyword: with") ||
		!strings.Contains(err.Error(), want) {
		t.Errorf("err = %v, want the syntax error at %s", err, want)
	}
}

// A dependency may await at its top level, as the collections fumadocs-mdx generates do. The SSR
// bundle keeps the await, loading it waits for it, and the check of the output still finds the
// places where it may load a module.
func TestSSRRunsTheTopLevelAwaitOfADependency(t *testing.T) {
	root := copyTestdata(t, "ssr", false)
	writeTree(t, root, map[string]string{
		"node_modules/awaits/package.json": `{"name":"awaits","type":"module","main":"index.js"}`,
		"node_modules/awaits/index.js": "const { word } = await import('./late.js')\n" +
			"const parts = await Promise.all([Promise.resolve('loaded'), " +
			"new Promise((resolve) => Promise.resolve().then(() => resolve(word)))])\n" +
			"export const value = parts.join(' ')\n",
		"node_modules/awaits/late.js":     "export const word = 'late'\n",
		"node_modules/loads/package.json": `{"name":"loads","main":"index.cjs"}`,
		"node_modules/loads/index.cjs":    "module.exports = function (name) {\n  return require(name)\n}\n",
		"awaits.ts":                       "import { value } from 'awaits'\nimport load from 'loads'\nglobalThis.load = load\nglobalThis.result = value\n",
	})
	code, output := buildPrinting(t, root, "awaits.ts")
	want := filepath.Join("node_modules", "loads", "index.cjs") + ":2:10 (loads): require loads a module"
	if !strings.Contains(output, want) {
		t.Errorf("the build prints:\n%s\nwant %s", output, want)
	}
	bytecode, err := ssr.Compile(code, 128<<20, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer bytecode.Close()
	vm, err := ssr.Load(bytecode, 128<<20, 0, 5*time.Second, false)
	if err != nil {
		t.Fatal(err)
	}
	defer vm.Close()
	if got, err := vm.Eval(context.Background(), "globalThis.result"); err != nil || got != "loaded late" {
		t.Errorf("result = %v, %v, want what the dependency awaited", got, err)
	}
}

// The SSR bundle takes the main files of packages and not their browser files. A browser file
// often takes what the browser has, as abort-controller takes AbortController from self, and
// beastjs has none of it: the render would fail where the main file works. Conditional exports
// leave the browser condition out too, a package may export there code that renders only in the
// browser.
func TestSSRKeepsTheMainFilesOfPackages(t *testing.T) {
	root := copyTestdata(t, "ssr", false)
	writeTree(t, root, map[string]string{
		"node_modules/two-mains/package.json":   `{"name":"two-mains","main":"index.js","browser":"browser.js"}`,
		"node_modules/two-mains/index.js":       "module.exports = class { get name() { return 'main' } }\n",
		"node_modules/two-mains/browser.js":     "const { Thing } = typeof self !== 'undefined' ? self : undefined\nmodule.exports = Thing\n",
		"node_modules/conditional/package.json": `{"name":"conditional","exports":{".":{"browser":"./client.js","default":"./server.js"}}}`,
		"node_modules/conditional/client.js":    "export default 'client'\n",
		"node_modules/conditional/server.js":    "export default 'server'\n",
		"mains.ts": "import Thing from 'two-mains'\nimport which from 'conditional'\n" +
			"globalThis.result = new Thing().name + ',' + which\n",
	})
	code, _ := buildPrinting(t, root, "mains.ts")
	if got := evalResult(t, code); got != "main,server" {
		t.Errorf("result = %q, want main,server", got)
	}
}

func TestSSRDefinesProductionGlobals(t *testing.T) {
	root := copyTestdata(t, "ssr", false)
	code, _ := buildScript(t, root, "define.ts")
	if got := evalResult(t, code); got != "production:true" {
		t.Fatalf("result = %q, want production:true", got)
	}
	if strings.Contains(code, "\n  ") {
		t.Errorf("SSR bundle is not minified: %.40s", code)
	}
}

func TestSSRSelectsCoreJSPropertyState(t *testing.T) {
	root := copyTestdata(t, "ssr", true)
	code, modules := buildScript(t, root, "url.ts")
	if hasModule(modules, "core-js/internals/weak-map-basic-detection.js") {
		t.Error("core-js WeakMap detection is still bundled")
	}
	if !slices.Contains(modules, "\x00tifa-core-js-property-state") {
		t.Errorf("core-js property state adapter not applied: %v", modules)
	}
	if got := evalResult(t, code); got != "SH-1042" {
		t.Fatalf("URL polyfill result = %q", got)
	}
}

// fakeCoreJS installs a core-js of version at dir whose internal state module is state.
func fakeCoreJS(t *testing.T, root, dir, version, state string) {
	t.Helper()
	writeTree(t, root, map[string]string{
		dir + "/package.json":                          `{"name":"core-js","version":"` + version + `"}`,
		dir + "/internals/internal-state.js":           state,
		dir + "/internals/weak-map-basic-detection.js": "module.exports = true",
	})
}

const coreJSState = "module.exports = require('../internals/weak-map-basic-detection') ? 'weak map' : 'properties'"

// The core-js adapter does not depend on the version: as long as the internal state module loads
// the WeakMap detection, it gets the property-backed state.
func TestSSRAdaptsCoreJSOfOtherVersions(t *testing.T) {
	root := copyTestdata(t, "ssr", false)
	fakeCoreJS(t, root, "node_modules/core-js", "3.99.0", coreJSState)
	var output strings.Builder
	_, modules, err := script(testdata(t), root, "core-js-state.ts", &output)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(modules, "\x00tifa-core-js-property-state") {
		t.Errorf("core-js property state adapter not applied: %v", modules)
	}
	if strings.Contains(output.String(), "core-js") {
		t.Errorf("warning for an adapted core-js:\n%s", output.String())
	}
}

// A core-js whose internal state no longer loads the WeakMap detection builds as it is, and the
// build says that the adapter did not apply.
func TestSSRWarnsWhenTheCoreJSAdapterDoesNotApply(t *testing.T) {
	for name, dir := range map[string]string{"installed": "node_modules/core-js", "linked": "vendor/core-js"} {
		t.Run(name, func(t *testing.T) {
			root := copyTestdata(t, "ssr", false)
			if name == "linked" {
				linkCoreJS(t, root)
			}
			fakeCoreJS(t, root, dir, "4.0.0", "module.exports = 'new state'")
			var output strings.Builder
			if _, _, err := script(testdata(t), root, "core-js-state.ts", &output); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(output.String(), "core-js 4.0.0") || !strings.Contains(output.String(), "WeakMap") {
				t.Errorf("no warning about the core-js adapter:\n%s", output.String())
			}
		})
	}
}

// fakeReactDOM installs a copy of the react-dom of testdata with version and server.edge.js
// changed, next to the react of testdata.
func fakeReactDOM(t *testing.T, root, version, entry string) {
	t.Helper()
	real, err := filepath.EvalSymlinks(filepath.Join(testModules(t), "react-dom"))
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "node_modules", "react-dom")
	if err := os.CopyFS(dir, os.DirFS(real)); err != nil {
		t.Fatal(err)
	}
	pkg, err := os.ReadFile(filepath.Join(dir, "package.json"))
	if err != nil {
		t.Fatal(err)
	}
	pkg = regexp.MustCompile(`"version": "[^"]+"`).ReplaceAll(pkg, []byte(`"version": "`+version+`"`))
	writeTree(t, root, map[string]string{"node_modules/react-dom/package.json": string(pkg)})
	if entry != "" {
		writeTree(t, root, map[string]string{"node_modules/react-dom/server.edge.js": entry})
	}
	if err := os.Symlink(filepath.Join(testModules(t), "react"), filepath.Join(root, "node_modules", "react")); err != nil {
		t.Fatal(err)
	}
}

// The renderer trimming reads the form of react-dom/server.edge.js, not its version or bytes.
func TestSSRTrimsReactDOMOfOtherVersions(t *testing.T) {
	source, err := os.ReadFile(filepath.Join(testModules(t), "react-dom", "server.edge.js"))
	if err != nil {
		t.Fatal(err)
	}
	root := copyTestdata(t, "ssr", false)
	fakeReactDOM(t, root, "19.4.0", "// another release\n"+string(source))
	var output strings.Builder
	code, modules, err := script(testdata(t), root, "react-dom-server.ts", &output)
	if err != nil {
		t.Fatal(err)
	}
	if hasModule(modules, "react-dom-server.edge.production.js") || !hasModule(modules, "react-dom-server-legacy.browser.production.js") {
		t.Errorf("not trimmed to the string renderer: %v", modules)
	}
	if got := evalResult(t, code); got != "function" {
		t.Errorf("result = %q", got)
	}
	if strings.Contains(output.String(), "react-dom") {
		t.Errorf("warning for a trimmed react-dom:\n%s", output.String())
	}
}

// A server.edge.js of a form the trimming does not know is bundled as it is, with both renderers,
// and the build says so. The stream renderer needs the host patches to load, which the bundle
// has, so it still runs in beastjs.
func TestSSRKeepsAReactDOMItCannotTrim(t *testing.T) {
	root := copyTestdata(t, "ssr", false)
	fakeReactDOM(t, root, "20.0.0", "'use strict';\n"+
		"const l = require('./cjs/react-dom-server-legacy.browser.production.js');\n"+
		"const b = require('./cjs/react-dom-server.edge.production.js');\n"+
		"Object.assign(exports, { renderToString: l.renderToString, renderToReadableStream: b.renderToReadableStream });\n")
	var output strings.Builder
	code, modules, err := script(testdata(t), root, "react-dom-server.ts", &output)
	if err != nil {
		t.Fatal(err)
	}
	if !hasModule(modules, "react-dom-server.edge.production.js") || !hasModule(modules, "react-dom-server-legacy.browser.production.js") {
		t.Errorf("not both renderers: %v", modules)
	}
	host, err := os.ReadFile(filepath.Join("..", "..", "js", "runtime", "host.js"))
	if err != nil {
		t.Fatal(err)
	}
	if got := evalResult(t, string(host)+"\n"+code); got != "function" {
		t.Errorf("result = %q", got)
	}
	if !strings.Contains(output.String(), "react-dom 20.0.0") {
		t.Errorf("no warning about the untrimmed react-dom:\n%s", output.String())
	}
}

// A require whose module name is known only at run time stays in the bundle, and beastjs has no
// require: the build warns of it at its place, with its package.
func TestSSRWarnsOfRequireLeftInDependencies(t *testing.T) {
	root := copyTestdata(t, "ssr", false)
	writeTree(t, root, map[string]string{
		"node_modules/dynamic-reader/package.json": `{"name":"dynamic-reader","main":"index.cjs"}`,
		"node_modules/dynamic-reader/index.cjs":    "module.exports = function (name) {\n  return require(name).sep\n}\n",
		"dynamic.ts":                               "import read from 'dynamic-reader'\nglobalThis.result = read('node:path')\n",
	})
	want := filepath.Join("node_modules", "dynamic-reader", "index.cjs") + ":2:10 (dynamic-reader): require loads a module"
	if _, got := buildPrinting(t, root, "dynamic.ts"); !strings.Contains(got, want) {
		t.Fatalf("the build prints:\n%s\nwant %s", got, want)
	}
}

// A require declared in a block is bound only in that block: a require after it is still the
// host's. The column counts UTF-16 units, as in the source map.
func TestSSRWarnsOfRequireOutsideTheBlockThatDeclaresIt(t *testing.T) {
	root := copyTestdata(t, "ssr", false)
	writeTree(t, root, map[string]string{
		"node_modules/dynamic-reader/package.json": `{"name":"dynamic-reader","main":"index.cjs"}`,
		"node_modules/dynamic-reader/index.cjs": "module.exports = function (name) {\n" +
			"  { const require = value => value; globalThis.label = require('本地标签') }\n" +
			"  try { name.x() } catch (require) {}\n" +
			"  return require(name).sep\n}\n",
		"dynamic.ts": "import read from 'dynamic-reader'\nglobalThis.result = read('node:path')\n",
	})
	_, got := buildPrinting(t, root, "dynamic.ts")
	if want := filepath.Join("dynamic-reader", "index.cjs") + ":4:10"; !strings.Contains(got, want) || strings.Count(got, "index.cjs:") != 1 {
		t.Fatalf("the build prints:\n%s\nwant one warning at %s", got, want)
	}
}

// No warning for a require the code never reaches in beastjs: one in dead code such as the branch
// of an if (false), one that a typeof require test guards, as UMD and isomorphic packages write
// it, and one the module declares itself, as a bundle made by browserify does.
func TestSSRDoesNotWarnOfRequireThatNeverRuns(t *testing.T) {
	root := copyTestdata(t, "ssr", false)
	writeTree(t, root, map[string]string{
		"node_modules/guarded/package.json": `{"name":"guarded","main":"index.cjs"}`,
		"node_modules/guarded/index.cjs": "module.exports = function (name) {\n" +
			"  if (false) return require(name).sep\n" +
			"  var a = typeof require === 'function' ? require(name) : 'a'\n" +
			"  var b = 'b'\n  if (typeof require !== 'undefined') b = require(name)\n" +
			"  var c = (typeof require == 'function' && require(name)) || 'c'\n" +
			"  var d = typeof require === 'undefined' || require(name) ? 'd' : 'x'\n" +
			"  var e = !(typeof require === 'function') ? 'e' : require(name)\n" +
			"  var g = 'function' === typeof module && typeof require == 'function' ? require(name) : 'g'\n" +
			"  return a + b + c + d + e + early(name) + g + own\n}\n" +
			"function early(name) {\n  if (typeof require === 'undefined') return 'f'\n  console.log(name)\n  return require(name)\n}\n" +
			"var load = (function (require) { return function (n) { return require(n) } })(function (n) { return n + '!' })\n" +
			"function local(name) { var require = function (n) { return n + '?' }; return require(name) }\n" +
			"var own = load('h') + local('i')\n",
		"guarded.ts": "import read from 'guarded'\nglobalThis.result = read('node:path')\n",
	})
	code, output := buildPrinting(t, root, "guarded.ts")
	if strings.Contains(output, "guarded") {
		t.Errorf("the build prints:\n%s", output)
	}
	if got := evalResult(t, code); got != "abcdefgh!i?" {
		t.Fatalf("result = %q", got)
	}
}

// A require next to a typeof test that does not guard it still gets a warning.
func TestSSRWarnsOfRequireTheTypeofTestDoesNotGuard(t *testing.T) {
	for name, body := range map[string]string{
		"other variable": "  return typeof define === 'function' ? require(name) : 'x'\n",
		"after the test": "  if (typeof require === 'function') console.log(name)\n  return require(name)\n",
		"wrong branch":   "  return typeof require === 'undefined' ? require(name) : 'x'\n",
		"wrong operator": "  return typeof require == 'function' || require(name)\n",
	} {
		t.Run(name, func(t *testing.T) {
			root := copyTestdata(t, "ssr", false)
			writeTree(t, root, map[string]string{
				"node_modules/unguarded/package.json": `{"name":"unguarded","main":"index.cjs"}`,
				"node_modules/unguarded/index.cjs":    "module.exports = function (name) {\n" + body + "}\n",
				"unguarded.ts":                        "import read from 'unguarded'\nglobalThis.result = read('node:path')\n",
			})
			if _, got := buildPrinting(t, root, "unguarded.ts"); !strings.Contains(got, filepath.Join("unguarded", "index.cjs")+":") {
				t.Fatalf("the build prints:\n%s\nwant the place of the require", got)
			}
		})
	}
}

func TestSSRStubsClientOnlyModules(t *testing.T) {
	root := copyTestdata(t, "ssr", false)
	code, modules := buildScript(t, root, "client-only.tsx")
	if hasModule(modules, "widget.client.tsx") {
		t.Fatal("client-only source bundled into SSR")
	}
	if got := evalResult(t, code); got != "Client-only module invoked during SSR" {
		t.Fatalf("result = %q", got)
	}
}

func TestSSRReportsMissingEntry(t *testing.T) {
	root := copyTestdata(t, "ssr", false)
	_, _, err := script(testdata(t), root, "missing.tsx", io.Discard)
	if err == nil || !strings.Contains(err.Error(), "missing.tsx") {
		t.Fatalf("err = %v, want error naming the entry", err)
	}
}

// linkCoreJS installs core-js the way a vendored or linked package would be:
// node_modules/core-js is a symlink to a directory outside node_modules.
func linkCoreJS(t *testing.T, root string) string {
	t.Helper()
	vendor := filepath.Join(root, "vendor", "core-js")
	if err := os.MkdirAll(filepath.Join(root, "node_modules"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(vendor, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(vendor, filepath.Join(root, "node_modules", "core-js")); err != nil {
		t.Fatal(err)
	}
	return vendor
}

func TestSSRAdaptsSymlinkedCoreJS(t *testing.T) {
	real, err := filepath.EvalSymlinks(filepath.Join(testModules(t), "core-js"))
	if err != nil {
		t.Fatal(err)
	}
	root := copyTestdata(t, "ssr", false)
	vendor := linkCoreJS(t, root)
	if err := os.CopyFS(filepath.Join(vendor, "internals"), os.DirFS(filepath.Join(real, "internals"))); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(real, "package.json"))
	if err != nil {
		t.Fatal(err)
	}
	writeTree(t, root, map[string]string{"vendor/core-js/package.json": string(data)})
	_, modules := buildScript(t, root, "core-js-state.ts")
	if !slices.Contains(modules, "\x00tifa-core-js-property-state") {
		t.Fatal("core-js property state adapter not applied to a symlinked core-js")
	}
	if hasModule(modules, "core-js/internals/weak-map-basic-detection.js") {
		t.Fatal("core-js WeakMap detection is still bundled")
	}
}

// manyRequires builds a bundle of a package with n requires and returns what the build printed
// and how long it took.
func manyRequires(t *testing.T, n int) (string, time.Duration) {
	t.Helper()
	root := copyTestdata(t, "ssr", false)
	var source strings.Builder
	for i := range n {
		fmt.Fprintf(&source, "exports.f%d = () => require(globalThis.n%d)\n", i, i)
	}
	writeTree(t, root, map[string]string{
		"node_modules/many/package.json": `{"name":"many","main":"index.js"}`,
		"node_modules/many/index.js":     source.String(),
		"many.ts":                        "import * as many from 'many'\nglobalThis.result = Object.keys(many).length\n",
	})
	start := time.Now()
	_, output := buildPrinting(t, root, "many.ts")
	return output, time.Since(start)
}

// Node may exit before it wrote all it printed to a pipe, and a long warning lost its end.
func TestSSRPrintsEveryWarning(t *testing.T) {
	const n = 20000
	output, _ := manyRequires(t, n)
	if got := strings.Count(output, " (many): require loads a module"); got != n {
		t.Errorf("%d warnings, want %d", got, n)
	}
	if !strings.Contains(output, fmt.Sprintf("node_modules/many/index.js:%d:", n)) {
		t.Errorf("the last require is not placed in its line:\n%.2000s", output)
	}
}

// The build places each require it warns of in the sources in about the same time, however many
// there are.
func TestSSRWarnsOfManyRequiresInTime(t *testing.T) {
	_, elapsed := manyRequires(t, 20000)
	t.Logf("the build took %s", elapsed)
	if elapsed > 3*time.Second {
		t.Errorf("the build took %s", elapsed)
	}
}

// serovalStringsPage serializes each string of strings.json with seroval alone, as seroval writes a
// string into the hydration script, and returns the serializations as a JSON array.
const serovalStringsPage = "import './host'\n" +
	"import { serialize } from 'seroval'\n" +
	"import strings from './strings.json'\n" +
	"globalThis.result = JSON.stringify((strings as string[]).map((s) => serialize(s)))\n"

// Go fills the slots of a page with ssr.ScriptString, which must write a text as seroval does: this
// is what the page held when the VM wrote the text itself. Every character below U+3000 alone, twice,
// between letters and padded to 63 and 64 code units (JSON.stringify for 64 and over, and for 2 and
// over with the tifa plugin), and the characters seroval escapes among others, in texts of several
// lengths.
func TestSSRScriptStringIsWhatSerovalWrites(t *testing.T) {
	var strs []string
	pad := func(s string, n int) string {
		for len([]rune(s)) < n {
			s = "x" + s
		}
		return s
	}
	for r := rune(0); r < 0x3000; r++ {
		if r >= 0xD800 && r < 0xE000 {
			continue
		}
		s := string(r)
		strs = append(strs, s, s+s, "a"+s+"b", pad(s, 63), pad(s, 64))
	}
	strs = append(strs, "😀", "a😀", "\"\\\n\r\b\t\f<  \x00\x0b\x1f</script>", "{\"a\":\"</script><!--\"}", " ", "a ", "é€林夏")
	for _, n := range []int{2, 3, 62, 63, 64, 65, 200} {
		strs = append(strs, strings.Repeat("ab<\"", n)[:n], strings.Repeat("é林", n)[:n*2], strings.Repeat("a ", n))
	}
	text, err := json.Marshal(strs)
	if err != nil {
		t.Fatal(err)
	}
	root := copyTestdata(t, "ssr", true)
	writeTree(t, root, map[string]string{"strings.tsx": serovalStringsPage, "strings.json": string(text)})
	code, printed := buildPrinting(t, root, "strings.tsx")
	if strings.Contains(printed, "seroval") {
		t.Errorf("the build prints:\n%s", printed)
	}
	var written []string
	if err := json.Unmarshal([]byte(evalResult(t, code)), &written); err != nil {
		t.Fatal(err)
	}
	if len(written) != len(strs) {
		t.Fatalf("%d serializations for %d strings", len(written), len(strs))
	}
	bad := 0
	for i, s := range strs {
		if want := `"` + ssr.ScriptString(s) + `"`; written[i] != want {
			if bad++; bad <= 10 {
				t.Errorf("seroval writes %.40q as %.60q, ScriptString as %.60q", s, written[i], want)
			}
		}
	}
	if bad > 0 {
		t.Errorf("%d of %d strings differ", bad, len(strs))
	}
}
