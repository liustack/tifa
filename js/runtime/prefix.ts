// The language prefix of the URLs of a site with languages. A router for one document gets a
// PrefixRewrite made for the language of that document: one VM renders pages of different
// languages one after another, so the language is a closure of the router and never a module
// variable. Only a site with languages makes one (i18n in .tifa/i18n.gen.ts is undefined without).

import type { AnyRouter, LocationRewrite } from '@tanstack/react-router'
import type { I18n } from '../i18n.gen'
import type { Tag } from './head'
import { isPublicFile, pageAt, routesAt } from './router'

// PrefixRewrite takes the language prefix off a URL on the way in and puts the prefix of the
// document's language on on the way out, for the routes that have that language.
export interface PrefixRewrite extends LocationRewrite {
  // output reads and writes url.pathname only, so router-core's buildLocation may build a link
  // without a URL when the path is plain (the SSR build does that, see routerCorePlugin).
  readonly pathOnly: true
  // The language of the document.
  readonly language: string
  // link is href as the document writes it: a path that starts with one / gets the prefix a Link to
  // it gets, with its query and hash kept. Any other href, a path of a file Go serves and a path no
  // route of the document's language claims stay as they are.
  link(href: string): string
  // Gives the rewrite the router it matches routes with. createAppRouter calls it.
  attach(router: AnyRouter): void
  // holds says whether the document can show the route that the plain path (no prefix) matches:
  // the route has the language of the document, or it has none and the document is in the
  // default language, which a route outside every area is in.
  holds(pathname: string): boolean
  // reaches says whether the document can go to the public URL href without loading a page: the
  // language of its prefix (the default language without one) is the document's, and holds, and
  // the path is no route of Go without a page.
  reaches(href: string): boolean
}

// prefixOf is the language the path starts with, if it is one of the site's.
function prefixOf(i18n: I18n, pathname: string): string | undefined {
  const first = pathname.split('/', 2)[1]
  return first !== undefined && i18n.languages.includes(first) ? first : undefined
}

// languageAt is the language of the document at a public path: its prefix, else the default.
export function languageAt(i18n: I18n, pathname: string): string {
  return prefixOf(i18n, pathname) ?? i18n.default
}

// A route of the site as the segments to match a pathname with: a literal is its text, a parameter
// null, and the rest of a path ({name...}) is true, which takes the remaining segments, none
// included. A trailing empty segment, the index of a folder, is dropped.
type Segments = ReadonlyArray<string | null | true>

function segmentsOf(path: string, mark: (segment: string) => string | null | true): Segments {
  const parts = path.split('/').slice(1)
  if (parts.length > 1 && parts[parts.length - 1] === '') parts.pop()
  return parts.map(mark)
}

// i18n.go, the routes of Go without a page, made once for the table of a site: the languages of
// each route, none outside every area, and its segments.
const goTables = new WeakMap<I18n, ReadonlyArray<{ languages: readonly string[]; segments: Segments }>>()

function goTable(i18n: I18n) {
  let table = goTables.get(i18n)
  if (!table) {
    table = i18n.go.flatMap(([languages, ...paths]) =>
      paths.map((path) => ({ languages, segments: segmentsOf(path, (s) => (!s.startsWith('{') ? s : s.endsWith('...}') ? true : null)) })),
    )
    goTables.set(i18n, table)
  }
  return table
}

// matches says whether the route segments takes the path parts. Like ServeMux, a segment is a
// literal or a parameter that takes any one segment but an empty one.
function matches(segments: Segments, parts: readonly string[]): boolean {
  const rest = segments[segments.length - 1] === true
  if (rest ? parts.length < segments.length - 1 : parts.length !== segments.length) return false
  return segments.every((segment, i) => segment === true || (segment === null ? parts[i] !== '' : segment === unescape(parts[i]!)))
}

// beats says whether the route a is more specific than b, two routes that take the same path: at the
// first segment where they differ a literal beats a parameter and a parameter beats a rest, and a
// route that ends where the other takes a rest beats it. This is how ServeMux picks between two
// patterns that match one path.
function beats(a: Segments, b: Segments): boolean {
  const rank = (segment: string | null | true) => (typeof segment === 'string' ? 2 : segment === null ? 1 : 0)
  for (let i = 0; i < Math.max(a.length, b.length); i++) {
    if (i >= a.length) return true
    if (i >= b.length) return false
    if (rank(a[i]!) !== rank(b[i]!)) return rank(a[i]!) > rank(b[i]!)
  }
  return false
}

// goAt gives the Go route without a page that serves pathname when it is the one that ServeMux picks,
// the most specific route that matches, a page of the tree included. undefined when a page serves it
// or no route of Go does.
function goAt(i18n: I18n, router: AnyRouter, pathname: string): { languages: readonly string[] } | undefined {
  const parts = pathname.split('/').slice(1)
  let best: { languages: readonly string[]; segments: Segments } | undefined
  for (const route of goTable(i18n)) if (matches(route.segments, parts) && (!best || beats(route.segments, best.segments))) best = route
  if (!best) return undefined
  const page = pageAt(router, pathname)
  return page && !beats(best.segments, segmentsOf(page.fullPath, (s) => (s === '$' ? true : s.startsWith('$') ? null : s))) ? undefined : best
}

function unescape(segment: string): string {
  try {
    return decodeURIComponent(segment)
  } catch {
    return segment
  }
}

export function makeRewrite(i18n: I18n, language: string): PrefixRewrite {
  let router: AnyRouter | undefined
  const strip = (pathname: string, prefix: string) => pathname.slice(prefix.length + 1) || '/'
  const go = (pathname: string) => goAt(i18n, router!, pathname)
  // The languages of the route that serves pathname, as the route tree tells them: the Layout that
  // shows the 404 of a path no route matches has its own.
  const languagesAt = (pathname: string): readonly string[] | undefined => {
    const route = go(pathname)
    if (route) return route.languages.length > 0 ? route.languages : undefined
    const matched = routesAt(router!, pathname)
    const id = matched[matched.length - 1]?.id
    return id === undefined ? undefined : i18n.routes[id]
  }
  const holds = (pathname: string) => {
    const languages = languagesAt(pathname)
    return languages ? languages.includes(language) : language === i18n.default
  }
  // A file Go serves answers at its own path only: a file of the public folder, and anything under
  // /assets/ or /__tifa/ that no route of the app serves.
  const isFile = (pathname: string) =>
    isPublicFile(router!, pathname) ||
    ((pathname.startsWith('/assets/') || pathname.startsWith('/__tifa/')) && !go(pathname) && !pageAt(router!, pathname))
  const shows = language !== i18n.default || i18n.always
  // prefixed is the public path of the plain path pathname.
  const prefixed = (pathname: string) =>
    shows && prefixOf(i18n, pathname) === undefined && !isFile(pathname) && languagesAt(pathname)?.includes(language)
      ? '/' + language + (pathname === '/' ? '' : pathname)
      : pathname
  // claimed is the languages of the route that serves pathname, undefined when no route does.
  const claimed = (pathname: string): readonly string[] | undefined => {
    const route = go(pathname)
    if (route) return route.languages
    const page = pageAt(router!, pathname)
    return page ? (i18n.routes[page.id] ?? []) : undefined
  }
  return {
    language,
    pathOnly: true,
    link(href) {
      if (!href.startsWith('/') || href.startsWith('//')) return href
      const end = href.search(/[?#]/)
      const path = end < 0 ? href : href.slice(0, end)
      // As Go gives a path of the site the prefix (withLanguage in server/language.go): not one that
      // starts with a language, not a file, and only one that a route with the language serves.
      if (!shows || prefixOf(i18n, path) !== undefined || isFile(path) || !claimed(path)?.includes(language)) return href
      return '/' + language + (path === '/' ? '' : path) + (end < 0 ? '' : href.slice(end))
    },
    attach(r) {
      router = r
      // The router parsed its first location before it had routes and this rewrite, so input
      // could not look at them. Giving it the rewrite now has it parse the location again.
      r.update({ rewrite: this })
      // navigate({ href }) and preloadRoute({ href }) read the prefix of an href, then input takes
      // it off: a URL of another language would land in this one. Such an href loads its document
      // (a preload of it does nothing). Every other navigation, a Link's included, goes through.
      const other = (opts: { href?: unknown }) =>
        typeof window !== 'undefined' &&
        typeof opts.href === 'string' &&
        opts.href.startsWith('/') &&
        !opts.href.startsWith('//') &&
        !this.reaches(opts.href)
      const { navigate, preloadRoute } = r
      r.navigate = ((opts: Parameters<typeof navigate>[0]) => {
        if (!other(opts)) return navigate(opts)
        window.location.assign(opts.href!)
        return Promise.resolve()
      }) as typeof navigate
      r.preloadRoute = ((opts: Parameters<typeof preloadRoute>[0]) =>
        other(opts) ? Promise.resolve(undefined) : preloadRoute(opts)) as typeof preloadRoute
    },
    holds,
    reaches(href) {
      const url = new URL(href, 'http://tifa.invalid')
      const prefix = prefixOf(i18n, url.pathname)
      if ((prefix ?? i18n.default) !== language) return false
      const plain = prefix === undefined ? url.pathname : strip(url.pathname, prefix)
      // A Go route has no page to show: the browser loads it from the server.
      return holds(plain) && !go(plain)
    },
    input: ({ url }) => {
      const prefix = prefixOf(i18n, url.pathname)
      if (prefix === undefined) return url
      const rest = strip(url.pathname, prefix)
      // A prefix that the route has no language for is a 404, as it is in Go: the URL stays whole,
      // so that no route matches it. (The router has no routes yet while it parses its first
      // location, attach parses it again.)
      // A file answers at its own path only: with a prefix it is a URL no route matches.
      if (router && (isFile(rest) || !languagesAt(rest)?.includes(prefix))) return url
      url.pathname = rest
      return url
    },
    output: ({ url }) => {
      url.pathname = prefixed(url.pathname)
      return url
    },
  }
}

// reaches says whether the router can go to the public URL href in place. A router without
// languages can go anywhere.
export function reaches(router: { options: { rewrite?: unknown } }, href: string): boolean {
  // attach gave the router its rewrite, and router-core keeps the object it was given in options.
  return (router.options.rewrite as PrefixRewrite | undefined)?.reaches(href) ?? true
}

// prefixLinks gives the links of the head the prefix the router's rewrite gives a Link: the href of
// each link tag that is a path (see PrefixRewrite.link). A link that names a language with hreflang
// is left as written. The meta, script and style tags and the tags of a router without languages
// are the ones given.
export function prefixLinks(router: { options?: { rewrite?: unknown } }, tags: ReadonlyArray<Tag>): Tag[] {
  const rewrite = router.options?.rewrite as PrefixRewrite | undefined
  if (!rewrite) return tags.slice()
  return tags.map((tag) => {
    const href = tag.attrs.href
    if (tag.tag !== 'link' || typeof href !== 'string' || Object.keys(tag.attrs).some((name) => name.toLowerCase() === 'hreflang')) return tag
    const linked = rewrite.link(href)
    return linked === href ? tag : { ...tag, attrs: { ...tag.attrs, href: linked } }
  })
}
