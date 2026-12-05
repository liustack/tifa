import type { ComponentType } from 'react'
import {
  createBrowserHistory,
  createMemoryHistory,
  createRouter,
  createSerializationAdapter,
  redirect,
  trimPathRight,
  type AnyRoute,
  type AnyRouter,
  type ErrorComponentProps,
  type HistoryLocation,
  type RouterHistory,
} from '@tanstack/react-router'
import { goJSON, TifaError, webTarget, type Source } from './data'
import { InvalidQuery } from './searchcodec'
import type { PrefixRewrite } from './prefix'
import type { SessionEnvelope } from './session'
import type { PageAlternates } from './head'

// RouterContext is the context of the root route. Loaders read their data through source, and
// chain says which Loads a path has: the IDs of the routes with a Go Load that the router matches
// there, from the root Layout down, which is what a data request counts its digits against.
export interface RouterContext {
  // False in a server render.
  browser: boolean
  source: Source
  chain: (pathname: string) => string[]
  // The language prefix of the document, left out on a site without languages.
  prefix?: PrefixRewrite
}

// Dehydrated is what the page carries from the server render to the browser besides the data:
// the build, and for an app with sessions the key of the copy and the session of the request.
export interface Dehydrated {
  buildId: string
  sessionKey?: string
  session?: SessionEnvelope
  language?: string
  alternates?: PageAlternates
}

export interface RouterOptions {
  // The build ID of a page the server renders.
  buildId?: string
  // The URL of a server render. Without it the router runs in the browser.
  serverURL?: string
  // The key of the browser's copy of the session, and the session of the request, which the page
  // carries to the browser. An app without sessions has neither.
  sessionKey?: string
  session?: SessionEnvelope
  // The language of the page a server render makes, which the page carries to the browser.
  language?: string
  // The versions of that page in other languages, which the page carries to the browser too.
  alternates?: PageAlternates
  // The nonce of a server render under a Content-Security-Policy, which the router writes on its
  // hydration scripts and its scroll restoration script (see RenderInput in server.tsx).
  nonce?: string
  // Receives what the page carried when the browser hydrates it.
  onHydrate?: (dehydrated: Dehydrated) => void
  // The history of a browser router, the browser's own by default. Tests pass a memory history.
  history?: RouterHistory
  // The language prefix of the document, made for its language. Left out on a site without
  // languages.
  rewrite?: PrefixRewrite
}

export function createAppRouter<TRouteTree extends AnyRoute>(
  routeTree: TRouteTree,
  source: Source,
  options: RouterOptions,
) {
  const { buildId, serverURL, onHydrate, sessionKey, session, language, alternates, nonce } = options
  const context: RouterContext = {
    browser: serverURL === undefined,
    source,
    chain: (pathname) => loadsAt(router, pathname),
    prefix: options.rewrite,
  }
  const router = createRouter({
    routeTree,
    context,
    isServer: serverURL !== undefined,
    history: serverURL
      ? createMemoryHistory({ initialEntries: [options.rewrite ? withRouterQuery(serverURL) : serverURL] })
      : (options.history ?? (options.rewrite ? browserHistory() : undefined)),
    // ServeMux matches paths case-sensitively and reads query values as strings.
    caseSensitive: true,
    parseSearch,
    stringifySearch,
    // A URL no route matches shows the notFoundComponent of the deepest Layout it matches in
    // that Layout's Outlet, after the Layouts above it have loaded. Go finds the same Layout
    // for that URL (notFoundAt in server/notfound.go) and runs the same Layout functions.
    notFoundMode: 'fuzzy',
    defaultPreload: 'intent',
    scrollRestoration: true,
    ssr: nonce === undefined ? undefined : { nonce },
    dehydrate: (): Dehydrated => {
      if (buildId === undefined) throw new Error('a server render needs the build ID')
      const out: Dehydrated = { buildId }
      if (sessionKey !== undefined) out.sessionKey = sessionKey
      if (session !== undefined) out.session = session
      if (language) out.language = language
      if (alternates) out.alternates = alternates
      return out
    },
    hydrate: (dehydrated: Dehydrated) => {
      if (onHydrate) onHydrate(dehydrated)
    },
  })
  // The constructor options leave serialization adapters to TanStack Start, the router reads
  // them from its options when it dehydrates and hydrates. Setting them on a router of its own
  // is not documented (TanStack/router#7796), so the router tests check that loader data still
  // goes through loaderDataAdapter.
  router.options.serializationAdapters = [loaderDataAdapter, tifaErrorAdapter]
  // The rewrite goes in after the router has its routes, see attach in prefix.ts.
  options.rewrite?.attach(router)
  return router
}

// loaderDataAdapter writes the data of a Load into the page as the JSON text Go sent it in, read
// back with JSON.parse in the browser, so the browser reads what the render read (see
// InjectedResult in data.ts). The default serializer walks every value and escapes strings one
// character at a time, which takes several times as long in the VM for the same data. Other
// values the router writes, such as errors and single values of a Load, still go through the
// default serializer.
const loaderDataAdapter = createSerializationAdapter({
  key: 'tifa.data',
  test: (value): value is object => typeof value === 'object' && value !== null && goJSON.has(value),
  toSerializable: (value: object) => goJSON.get(value)!,
  fromSerializable: (text: string) => JSON.parse(text) as object,
})

// tifaErrorAdapter carries a TifaError from the server render to the browser as a TifaError with
// its status and fields. The default serializer would make it a plain Error, and the
// ErrorBoundary components would show something else after hydration.
const tifaErrorAdapter = createSerializationAdapter({
  key: 'tifa.TifaError',
  test: (value): value is TifaError => value instanceof TifaError,
  toSerializable: (error: TifaError) => ({ status: error.status, message: error.message, fields: error.fields }),
  fromSerializable: (value: { status: number; message: string; fields: Record<string, string> }) =>
    new TifaError(value.status, value.message, value.fields),
})

// A redirect a Load asked for carries this option, so that the server render can tell it from the
// one the router throws itself for a URL it spells differently (see canonicalStatus in server.tsx).
export const askedByLoad = 'tifaAskedByLoad'

// routesAt lists the routes the router matches for pathname, from the root down. A URL the router
// does not match whole shows a 404 inside one Layout, as it decides in matchRoutesInternal (the
// deepest matched route with a notFoundComponent, else the deepest with children), and only the
// Layouts down to that one count.
export function routesAt(router: AnyRouter, pathname: string): readonly AnyRoute[] {
  const [matched, params, found] = router.getMatchedRoutes(pathname)
  const missing = found ? found.path !== '/' && params['**'] : pathname.replace(/\/+$/, '') !== ''
  if (!missing) return matched
  const last = (keep: (route: AnyRoute) => unknown) => {
    for (let i = matched.length - 1; i >= 0; i--) if (keep(matched[i])) return i
    return -1
  }
  const end = last((route) => route.options.notFoundComponent)
  return matched.slice(0, Math.max(end >= 0 ? end : last((route) => route.children), 0) + 1)
}

// loadsAt lists the IDs of the Loads the router runs for pathname, from the root Layout down. Go
// finds the same Layout for a URL that shows a 404 (notFoundAt in server/notfound.go) and runs the
// Loads of its chain.
function loadsAt(router: AnyRouter, pathname: string): string[] {
  return routesAt(router, pathname)
    .map((route) => (route.options.staticData as Partial<LoadData> | undefined)?.load)
    .filter((id): id is string => id !== undefined)
}

// LoadData is the staticData of a route with a Go Load: the ID of that Load, and the query parameters
// it reads, sorted, when it reads some (the canonical link keeps them, see versionsOf in alternates.ts).
interface LoadData {
  load: string
  query?: readonly string[]
  // The query parameters that are whole numbers, floats and bools, or lists of them, each sorted: an
  // empty value of one is a parameter that was not passed, and a number is written the shortest way.
  whole?: readonly string[]
  floats?: readonly string[]
  bools?: readonly string[]
}

// load is the loader of every route with a Go Load: it asks the source for the route's result
// at the URL being loaded. preload is true when the router loads it ahead of a navigation. A
// redirect becomes redirect(), a failure, 404 included, a TifaError for the Error components.
export async function load<T>(
  context: RouterContext,
  id: string,
  location: { pathname: string; searchStr: string; publicHref: string },
  preload: boolean,
): Promise<T> {
  // A site with languages sends the public URL, the one with the prefix, which is what Go routes.
  // The chain is worked out on the plain path the routes see.
  const url = context.prefix ? withoutHash(location.publicHref) : location.pathname + location.searchStr
  const result = await context.source(url, id, {
    // Only a request from the browser needs it, a server render has its data injected.
    chain: () => context.chain(location.pathname),
    preload,
  })
  if (result.status === 200) return result.data as T
  if (result.location !== undefined) {
    // One document holds one language: a redirect to another one loads that document. The loader
    // stays pending while the browser leaves. A preload goes nowhere: the router drops a
    // redirect that asks for a document load.
    if (context.browser && context.prefix && !context.prefix.reaches(result.location)) {
      // Only a web address: window.location.assign runs a javascript: one, and redirect() checks
      // none of what it is given as href.
      webTarget(result.location, `the data of ${id}`)
      if (preload) throw redirect({ href: result.location, reloadDocument: true })
      window.location.assign(result.location)
      return new Promise<never>(() => {})
    }
    throw redirect({ href: result.location, statusCode: result.status, [askedByLoad]: true } as Parameters<typeof redirect>[0])
  }
  throw new TifaError(result.status, result.error ?? `route ${id} failed with status ${result.status}`)
}

function withoutHash(href: string): string {
  const hash = href.indexOf('#')
  return hash < 0 ? href : href.slice(0, hash)
}

// PageData is the staticData of a route with a page.tsx. Nothing else carries the marker, so a
// URL is a page when the route that matches it whole has one.
interface PageData {
  page?: true
}

// RootData is the staticData of the root route: the URL paths of the files in the public folder.
interface RootData {
  publicPaths: readonly string[]
}

// servedByGo says whether Go answers pathname with something other than a page: the files of the
// public folder, which it serves before it routes, the bundle under /assets/ and what tifa keeps
// under /__tifa/. A router that took one for a page, as /favicon.svg is for an app with a
// parameter folder at the root of app/, would ask for navigation data instead of the file.
function servedByGo(publicPaths: readonly string[], pathname: string) {
  if (pathname.startsWith('/assets/') || pathname.startsWith('/__tifa/')) return true
  // The router keeps the path escaped, the list holds the names of the files, and Go compares the
  // decoded path. A malformed escape names no file.
  try {
    return publicPaths.includes(decodeURIComponent(pathname))
  } catch {
    return false
  }
}

// isPublicFile says whether pathname is the path of a file of the public folder.
export function isPublicFile(router: AnyRouter, pathname: string): boolean {
  const { publicPaths } = router.routeTree.options.staticData as RootData
  try {
    return publicPaths.includes(decodeURIComponent(pathname))
  } catch {
    return false
  }
}

// leave is the beforeLoad of the root route. A navigation in the browser to a path Go serves as a
// file loads the document instead, and so does a preload of it, which the router drops. A server
// render does not: Go renders a path under /assets/ or /__tifa/ that no file answers, and a page
// may live there, so a redirect would send the browser to the same URL again and again.
export function leave(publicPaths: readonly string[]) {
  return ({ context, location }: { context: RouterContext; location: { pathname: string; href: string; publicHref: string } }) => {
    if (!context.browser) return
    // A page that the document's language cannot show is another document: the public URL names
    // another language, or the route has other languages, or none while the document is in a
    // language of its own. The public URL decides, whatever started the navigation: a Link, a
    // `to` or an href with a prefix, or a URL pushed on the history.
    if (servedByGo(publicPaths, location.pathname) || (context.prefix && !context.prefix.reaches(location.publicHref)))
      throw redirect({ href: location.publicHref, reloadDocument: true })
  }
}

// isPage says whether pathname is a page of the app: a path Go serves as a file is none, nor is a
// URL that no route with a page matches whole. API routes and URLs that show a 404 are no pages.
export function isPage(router: AnyRouter, pathname: string): boolean {
  const { publicPaths } = router.routeTree.options.staticData as RootData
  if (servedByGo(publicPaths, pathname)) return false
  return pageAt(router, pathname) !== undefined
}

// pageAt is the route with a page that matches the whole of pathname, undefined when there is none.
export function pageAt(router: AnyRouter, pathname: string): AnyRoute | undefined {
  // A URL that only starts with the path of a route matches that route with the rest in **.
  const [, params, found] = router.getMatchedRoutes(pathname)
  if (params['**'] !== undefined) return undefined
  return (found?.options.staticData as PageData | undefined)?.page === true ? found : undefined
}

// notFoundMessage is the public message of a 404, the one Go gives tifa.ErrNotFound.
const notFoundMessage = 'Not Found'

// unmatched is the loader of the index route that tifa build adds below a Layout without a page
// at its own URL. Go matches no route there and answers with a 404 inside the Layout, so the
// route fails with one, which its Error shows in the Layout's Outlet.
export function unmatched(): never {
  throw new TifaError(404, notFoundMessage)
}

// outside makes the params.parse of the route that tifa build adds for the rest of a URL below
// the root Layout. The router matches a URL that no route below the root Layout starts with the
// root route alone, without the root Layout, so this route takes such a URL and fails with a 404
// inside the root Layout. It turns down every other URL, which the router then matches in part,
// with the 404 inside the deepest Layout it matches. A prefix holds the segments of a path that a
// URL may start with, null for a parameter, which takes any segment but an empty one.
export function outside(prefixes: ReadonlyArray<ReadonlyArray<string | null>>) {
  return (params: { _splat?: string }) => {
    const parts = (params._splat ?? '').split('/')
    const starts = prefixes.some(
      (prefix) => prefix.length <= parts.length && prefix.every((segment, i) => (segment === null ? parts[i] !== '' : segment === parts[i])),
    )
    // The router leaves out a match whose parse returns false.
    return starts ? (false as never) : {}
  }
}

// missing makes the notFoundComponent of a Layout from the Error it shows: a URL that matches
// nothing below the Layout reaches that Error as a TifaError with status 404. preload loads a
// lazy Error with the route, so hydration does not wait for it.
export function missing(Error: ComponentType<ErrorComponentProps> & { preload?: () => Promise<void> | undefined }) {
  const error = new TifaError(404, notFoundMessage)
  const NotFound = () => <Error error={error} reset={() => {}} />
  NotFound.preload = Error.preload
  return NotFound
}

// parseSearch reads the query the way Go does: every value is a string, and a key given
// more than once holds the array of its values. The object has no prototype, so a key such as
// __proto__ is a parameter like any other. Like Go's url.ParseQuery it skips an empty part, a part
// with a semicolon and a part with a % that two hex digits do not follow, so the server, which
// renders with what Go reads, and the browser find the same matches. Bytes that are no UTF-8 read
// as U+FFFD, as URLSearchParams reads them, where Go keeps the bytes.
export function parseSearch(searchStr: string): Record<string, string | string[]> {
  const search: Record<string, string | string[]> = Object.create(null)
  for (const part of (searchStr.startsWith('?') ? searchStr.slice(1) : searchStr).split('&')) {
    if (part === '' || part.includes(';')) continue
    const at = part.indexOf('=')
    const key = unescapeQuery(at < 0 ? part : part.slice(0, at))
    const value = unescapeQuery(at < 0 ? '' : part.slice(at + 1))
    if (key === undefined || value === undefined) continue
    const previous = search[key]
    if (previous === undefined) search[key] = value
    else if (Array.isArray(previous)) previous.push(value)
    else search[key] = [previous, value]
  }
  return search
}

const badEscape = /%(?![0-9A-Fa-f]{2})/

let utf8: TextDecoder | undefined

// unescapeQuery decodes one name or value of a query as url.QueryUnescape does, undefined where Go
// gives an error.
function unescapeQuery(text: string): string | undefined {
  if (badEscape.test(text)) return undefined
  text = text.replace(/\+/g, ' ')
  if (!text.includes('%')) return text
  try {
    return decodeURIComponent(text)
  } catch {
    // Escapes of bytes that are no UTF-8.
    const bytes: number[] = []
    const encoder = new TextEncoder()
    for (let i = 0; i < text.length; ) {
      if (text[i] === '%') {
        bytes.push(parseInt(text.slice(i + 1, i + 3), 16))
        i += 3
        continue
      }
      const char = String.fromCodePoint(text.codePointAt(i)!)
      bytes.push(...encoder.encode(char))
      i += char.length
    }
    utf8 ??= new TextDecoder()
    return utf8.decode(new Uint8Array(bytes))
  }
}

// stringifySearch writes a query parseSearch reads back as the same values, spelled the way
// browsers and forms send it, so the router keeps the URL of a request as it is: a space is +,
// and only the characters that would change the meaning, or that browsers escape, are escaped.
// The names are in order (byName), as Go writes the URL it renders a page at (renderURL in
// server/page.go), and the values of a name keep theirs. So a search object writes the same address
// whatever order its keys came in: a link built from the query of the page, such as
// search={(prev) => ({ ...prev, page: 2 })}, gets the same href on the server, whose router reads
// the render URL, and in the browser, whose router reads the address bar. The keys are those a for
// in loop gives, and a search whose keys come in order, as the router reads them from an address,
// is written as it goes, with no list of the keys.
export function stringifySearch(search: Record<string, unknown>): string {
  let text = ''
  let last: string | undefined
  for (const key in search) {
    if (last !== undefined && byName(last, key) > 0) {
      const keys: string[] = []
      for (const name in search) keys.push(name)
      text = ''
      for (const name of keys.sort(byName)) text = writeParameter(text, name, search[name])
      return text
    }
    last = key
    text = writeParameter(text, key, search[key])
  }
  return text
}

// writeParameter is text with the parameter name and its value, or each item of a list, after it.
function writeParameter(text: string, key: string, value: unknown): string {
  if (value === undefined) return text
  if (Array.isArray(value)) {
    // The name is written for the first item, as an empty list has none to write it for.
    let name: string | undefined
    for (const item of value) {
      name ??= encodeQueryPart(key) + '='
      text += (text === '' ? '?' : '&') + name + encodeQueryPart(String(item))
    }
    return text
  }
  return text + (text === '' ? '?' : '&') + encodeQueryPart(key) + '=' + encodeQueryPart(String(value))
}

// byName orders two names of a query by their code points, as Go orders their UTF-8 bytes. The
// comparison of strings in JavaScript goes by UTF-16 units, which puts a character above U+FFFF,
// written with two surrogates (D800 to DFFF), before one from E000 to FFFF.
function byName(a: string, b: string): number {
  const n = Math.min(a.length, b.length)
  for (let i = 0; i < n; i++) {
    let x = a.charCodeAt(i)
    let y = b.charCodeAt(i)
    if (x === y) continue
    if (x >= 0xd800 && y >= 0xd800) {
      x = x < 0xe000 ? x + 0x2000 : x - 0x800
      y = y < 0xe000 ? y + 0x2000 : y - 0x800
    }
    return x - y
  }
  return a.length - b.length
}

// inNameOrder reports whether the names of a query come in the order stringifySearch writes them.
// It reads the names as parseSearch does and skips the parts it skips.
function inNameOrder(searchStr: string): boolean {
  let last: string | undefined
  for (const part of (searchStr.startsWith('?') ? searchStr.slice(1) : searchStr).split('&')) {
    if (part === '' || part.includes(';')) continue
    const at = part.indexOf('=')
    const name = unescapeQuery(at < 0 ? part : part.slice(0, at))
    if (name === undefined || unescapeQuery(at < 0 ? '' : part.slice(at + 1)) === undefined) continue
    if (last !== undefined && byName(last, name) > 0) return false
    last = name
  }
  return true
}

// routerQuery is a query spelled the way stringifySearch writes it.
function routerQuery(search: string) {
  return stringifySearch(parseSearch(search))
}

// A router with a rewrite takes the URL its history gives as the public URL of the location, where
// one without a rewrite takes the URL with the query in its own spelling (parseLocation in
// @tanstack/router-core). A server render, and in the browser the Transitioner of
// @tanstack/react-router, compare that URL with the one the router builds for the location, and go
// to the built one when they differ. So with a rewrite another spelling of the same query, such as
// %20 for + or %2F for /, would look like another URL.
// The histories of a router with a rewrite give it the query in its own spelling, as the router
// without one reads it, and a URL that differs in its path still goes to the router's own.

// withRouterQuery is url with its query in the router's spelling, for the history of a server
// render. Without it /store?next=%2Fa would redirect to /store?next=/a.
function withRouterQuery(url: string) {
  const at = url.indexOf('?')
  return at < 0 ? url : url.slice(0, at) + routerQuery(url.slice(at))
}

// browserHistory is the history of the browser with the query of the address bar read in the
// router's spelling and order, for a router with a rewrite. The address bar keeps the spelling the
// visitor wrote (cleanAddress writes it again only when the names are out of order or a value is
// cleaned): without this the router would replace it
// with its own spelling right after hydration, and load the page again. It reads the location as the default one of @tanstack/history does (parseHref):
// a path that starts with several slashes keeps one, and a state without a key gets a new one.
// @tanstack/history does export parseHref, but react-router does not re-export it and an app does
// not install @tanstack/history itself, so this is a copy. TanStackCopies in internal/bundle
// fingerprints the original.
export function browserHistory(win: Window = window): RouterHistory {
  return createBrowserHistory({
    window: win,
    parseLocation: (): HistoryLocation => {
      const pathname = win.location.pathname.replace(/^\/{2,}/, '/')
      const search = routerQuery(win.location.search)
      const hash = win.location.hash
      let state = win.history.state as HistoryLocation['state'] | null
      if (!state) {
        const key = Math.random().toString(36).slice(2, 10)
        state = { __TSR_index: 0, key, __TSR_key: key }
      }
      return { href: pathname + search + hash, pathname, search, hash, state }
    },
  })
}

// The characters encodeURIComponent escapes that browsers send as they are and Go's
// url.ParseQuery reads back as the same character. A semicolon is not one of them: ParseQuery
// drops a parameter holding one, so it stays %3B. So do & = + % #, which encodeURIComponent
// escapes and this list leaves escaped.
const keptInQuery = /%(24|2C|2F|3A|3F|40|5B|5C|5D|5E|60|7B|7C|7D)/g

// A value of letters, digits and -._~ is written as it is: encodeURIComponent leaves each of them
// alone, and so do the replacements below. Most names and values of a query are such text.
const needsEscape = /[^A-Za-z0-9\-._~]/

function encodeQueryPart(text: string) {
  if (!needsEscape.test(text)) return text
  return encodeURIComponent(text)
    .replace(keptInQuery, (escape) => decodeURIComponent(escape))
    .replace(/'/g, '%27')
    .replace(/%20/g, '+')
}

// cleanAddress writes the address of the page the way the router reads it, before the page is taken
// over, when the two differ. An empty value of a number or a bool is a parameter that was not passed
// (searchCodec), so the router writes the address without it, and the server rendered the page for
// that address (renderURL). The router does the same as it mounts (the Transitioner of TanStack),
// but then the history has told it of a new location and it loads the page again, with a request
// for the data the page already has. Done here, before it has anything to tell, the address bar
// changes and nothing loads: the page is the one of the address it now has.
// It also puts the parameters of the address in the order of their names, as the router writes
// them (stringifySearch), and keeps every one, those no Load reads included. The router reads the
// query as it is whatever its order, so this only changes what the address bar shows. search is the
// query of the address bar: the history of a router with a rewrite (browserHistory) gives the router
// the query already in its order.
export function cleanAddress(router: AnyRouter, search: string = router.history.location.search): void {
  router.updateLatestLocation()
  const here = router.latestLocation
  const clean = router.buildLocation({
    to: here.pathname,
    search: true,
    params: true,
    hash: true,
    state: true,
    _includeValidateSearch: true,
  } as never)
  if (trimPathRight(here.publicHref) !== trimPathRight(clean.publicHref) || !inNameOrder(search))
    router.history.replace(clean.publicHref, here.state, { ignoreBlocker: true })
}

// searchFailed is the onError of a route that has a codec for its query parameters. The router wraps
// what a validateSearch throws in a SearchParamError, so the error a page shows would be that one and
// not what Go answers for the same address, a TifaError with status 400. It throws the TifaError in
// its place, which the router shows, and which the server render writes into the page for the
// browser (tifaErrorAdapter).
export function searchFailed(error: unknown): void {
  const cause = (error as { cause?: unknown } | null)?.cause
  if (cause instanceof InvalidQuery) throw new TifaError(cause.status, cause.message)
}

// pick keeps the query parameters a Load reads, for loaderDeps. Other parameters then do not
// refetch. Like parseSearch it builds an object without a
// prototype, so __proto__ is kept as a value instead of being taken as the prototype.
export function pick(search: object, keys: string[]): Record<string, unknown> {
  const values = search as Record<string, unknown>
  const picked: Record<string, unknown> = Object.create(null)
  for (const key of keys) if (Object.hasOwn(values, key)) picked[key] = values[key]
  return picked
}

// DefaultError is the Error of a route with no Error of its own or above it: the 404 page for a
// TifaError with status 404, and an error page for anything else.
export function DefaultError({ error }: ErrorComponentProps) {
  if (error instanceof TifaError && error.status === 404)
    return (
      <main>
        <h1>Page not found</h1>
      </main>
    )
  return (
    <main>
      <h1>Something went wrong</h1>
      <p>{error instanceof TifaError ? error.message : 'Reload the page to try again.'}</p>
    </main>
  )
}
