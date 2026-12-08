// Run by TestGeneratedRouterRootArea in Node, against an app whose whole site is one area (the
// _locales folder is in app/ itself) with a sub-area that has one language, a Go route and a page
// that could both answer the same URL, and a page below /assets/.
import { createMemoryHistory } from '@tanstack/react-router'
import { routeTree, htmlAttributes } from './.tifa/routes'
import { i18n } from './.tifa/i18n.gen'
import { createAppRouter, browserHistory } from './.tifa/runtime/router'
import { makeRewrite, reaches, prefixLinks } from './.tifa/runtime/prefix'
import { headTags } from './.tifa/runtime/head'
import { languagesOf, noteAlternates, startAlternates } from './.tifa/runtime/alternates'
import { serve } from './.tifa/runtime/server'
import type { RouteResult } from './.tifa/runtime/data'

const tests: Array<[string, () => Promise<void>]> = []
const test = (name: string, fn: () => Promise<void>) => tests.push([name, fn])
function assert(condition: unknown, message: string): asserts condition {
  if (!condition) throw new Error(message)
}
if (!i18n) throw new Error('the app has no languages')
const languages = i18n
serve(routeTree, htmlAttributes)

async function client(url: string, language: string, always = false) {
  ;(globalThis as any).window = { location: { href: 'http://shop.test' + url, origin: 'http://shop.test', pathname: url, assign: () => {} } }
  const router = createAppRouter(routeTree, async (): Promise<RouteResult> => ({ status: 200, data: null }), {
    history: createMemoryHistory({ initialEntries: [url] }),
    rewrite: makeRewrite({ ...languages, always }, language),
  })
  await router.load()
  return router
}
const href = (router: any, to: string) => router.buildLocation({ to }).publicHref

test('a route Go serves is prefixed by the most specific route that matches, as ServeMux picks it', async () => {
  const en = await client('/en-US', 'en-US')
  // A Go route beats the page with a parameter that matches the same URL, and the browser loads it.
  assert(href(en, '/blog/feed.xml') === '/en-US/blog/feed.xml', href(en, '/blog/feed.xml'))
  assert(reaches(en, '/en-US/blog/feed.xml') === false, 'the feed is shown as a page')
  assert(href(en, '/blog/hello') === '/en-US/blog/hello' && reaches(en, '/en-US/blog/hello') === true, 'the post')
  // A Go route of a sub-area with one language beats the route with a parameter of the whole site.
  assert(href(en, '/a/b') === '/a/b', href(en, '/a/b'))
  assert(href(en, '/a/c') === '/en-US/a/c', href(en, '/a/c'))
  const zh = await client('/', 'zh-CN')
  assert(href(zh, '/a/b') === '/a/b' && href(zh, '/blog/feed.xml') === '/blog/feed.xml', 'zh-CN')
  const always = await client('/zh-CN', 'zh-CN', true)
  assert(href(always, '/blog/feed.xml') === '/zh-CN/blog/feed.xml' && href(always, '/a/b') === '/zh-CN/a/b', 'always')
})

// With site.url Tifa answers these files only at their own paths, never with a prefix.
test('the files of the site are no pages and have no prefix', async () => {
  const en = await client('/en-US', 'en-US')
  for (const file of ['/sitemap.xml', '/robots.txt', '/llms.txt', '/llms-full.txt']) {
    assert(href(en, file) === file, `${file}: ${href(en, file)}`)
    assert(reaches(en, '/en-US' + file) === false && reaches(en, file) === false, `${file} is shown in place`)
  }
  // The Markdown version of a page is served in every language, with the prefix.
  assert(href(en, '/blog/hello.md') === '/en-US/blog/hello.md', href(en, '/blog/hello.md'))
  // A Go route with only a POST is no link target, and stays out of the table unless it answers a URL
  // of a page, as /blog/draft answers one of /blog/{slug}: ServeMux gives it that GET, a 405.
  const table = JSON.stringify(languages.go)
  assert(!table.includes('/hook') && table.includes('/blog/draft'), table)
  assert(reaches(en, '/en-US/blog/draft') === false && reaches(en, '/en-US/blog/hello') === true, 'the route of the POST')
})

test('the links of a head follow what Go does with a path', async () => {
  const links = async (url: string, language: string, always = false) => {
    const router = await client(url, language, always)
    return prefixLinks(router as any, headTags(router.state.matches as never))
      .filter((t) => t.tag === 'link')
      .map((t) => `${t.attrs.hrefLang ?? t.attrs.hreflang ?? t.attrs.rel}=${t.attrs.href}`)
  }
  const want = (p: string) => [
    `alternate=${p}/rss.xml`, // the documentHead of the root Layout
    'sitemap=/sitemap.xml',
    `alternate=${p}/rss.xml`,
    'alternate=/en-US/rss.xml',
    'zh-CN=/',
    'zh-CN=/blog',
    'icon=/x.svg',
    `prefetch=${p}/assets/x`,
    `prefetch=${p}/blog/hello`,
    'prefetch=/nowhere',
  ]
  const en = await links('/en-US', 'en-US')
  assert(JSON.stringify(en) === JSON.stringify(want('/en-US')), JSON.stringify(en))
  const zh = await links('/', 'zh-CN')
  assert(JSON.stringify(zh) === JSON.stringify(want('')), JSON.stringify(zh))
  const always = await links('/zh-CN', 'zh-CN', true)
  assert(JSON.stringify(always) === JSON.stringify(want('/zh-CN')), JSON.stringify(always))
})

// The documentHead of the root Layout is the head of every page: its links get the prefix too.
test('the links of the documentHead get the prefix, in the server render', async () => {
  for (const [url, language, prefix] of [['/', 'zh-CN', ''], ['/en-US', 'en-US', '/en-US']] as const) {
    ;(globalThis as any).renderResult = undefined
    ;(globalThis as any).startRender(JSON.stringify({ url, buildId: 'b1', data: {}, language }), '"x"')
    for (let i = 0; i < 1000 && (globalThis as any).renderResult === undefined; i++) await new Promise((r) => setTimeout(r, 0))
    const html: string = (globalThis as any).renderResult ?? ''
    assert(html.includes(`<link rel="alternate" type="application/atom+xml" href="${prefix}/rss.xml">`), `${language}: ${html.slice(0, 600)}`)
  }
})

// A file only answers at its own path: the URL of a file with a language prefix is a 404 page, which
// the server renders and the browser reads as it is, with no redirect to the file.
test('a file of public/ under a prefix is a 404, not a redirect to the file', async () => {
  ;(globalThis as any).renderResult = undefined
  ;(globalThis as any).startRender(JSON.stringify({ url: '/en-US/x.svg', buildId: 'b1', data: {}, language: 'en-US', status: 404 }), '"x"')
  for (let i = 0; i < 1000 && (globalThis as any).renderResult === undefined; i++) await new Promise((r) => setTimeout(r, 0))
  const result: string = (globalThis as any).renderResult ?? ''
  assert(!result.includes('"redirect"'), result.slice(0, 200))
  const at = new URL('http://shop.test/en-US/x.svg')
  const write = function (this: { state: unknown }, state: unknown) {
    this.state = state
  }
  ;(globalThis as any).window = {
    origin: at.origin,
    location: { href: at.href, origin: at.origin, pathname: at.pathname, search: '', hash: '', assign() {} },
    history: { state: null, length: 1, pushState: write, replaceState: write },
    document: { baseURI: at.href },
    addEventListener() {},
    removeEventListener() {},
  }
  const router = createAppRouter(routeTree, async (): Promise<RouteResult> => ({ status: 200, data: null }), { history: browserHistory(), rewrite: makeRewrite(languages, 'en-US') })
  router.updateLatestLocation()
  const location = router.latestLocation
  const built = router.buildLocation({ to: location.pathname, search: true, params: true, hash: true, state: true, _includeValidateSearch: true } as never)
  router.history.destroy()
  assert(location.publicHref === '/en-US/x.svg' && built.publicHref === '/en-US/x.svg', `${location.publicHref} ${built.publicHref}`)
})

// When the whole site is one area, the home of a language is the home page of the site.
test('the language switch of a page with no version in a language goes to the home page of that language', async () => {
  const router = await client('/en-US/blog/hello', 'en-US')
  startAlternates(undefined, router as never, i18n)
  const links = () => languagesOf(router as never, 'en-US', undefined).map((l) => `${l.language} ${l.url} ${l.samePage}`).join('|')
  assert(links() === 'zh-CN /blog/hello true|en-US /en-US/blog/hello true', links())
  noteAlternates('/en-US/blog/hello', { list: [{ language: 'en-US', url: '/en-US/blog/hello' }] })
  router.history.push('/en-US/blog/hello?x=1')
  await router.load()
  assert(links() === 'zh-CN / false|en-US /en-US/blog/hello true', links())
  const zh = await client('/blog/hello', 'zh-CN')
  noteAlternates('/blog/hello', { list: [{ language: 'zh-CN', url: '/blog/hello' }] })
  zh.history.push('/blog/hello?x=1')
  await zh.load()
  const got = languagesOf(zh as never, 'zh-CN', undefined).map((l) => `${l.language} ${l.url} ${l.samePage}`).join('|')
  assert(got === 'zh-CN /blog/hello true|en-US /en-US false', got)
})

;(async () => {
  let failed = 0
  for (const [name, fn] of tests) {
    try {
      await fn()
      console.log('ok  ', name)
    } catch (error) {
      failed++
      console.log('FAIL', name)
      console.log((error as Error).stack)
    }
  }
  if (failed > 0) throw new Error(`${failed} of ${tests.length} tests failed`)
})()
