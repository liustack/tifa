// Run by TestGeneratedRouterPrefixesLanguages in Node, against the route tree generated for this
// app: a store in zh-CN and en-US next to a page outside every area. The URLs a router builds, the
// requests it makes, which navigations leave the document, and one VM rendering the two languages
// one after another.
import { createMemoryHistory, isRedirect } from '@tanstack/react-router'
import { routeTree, htmlAttributes } from './.tifa/routes'
import { i18n } from './.tifa/i18n.gen'
import { browserHistory, cleanAddress, createAppRouter, load, type RouterContext } from './.tifa/runtime/router'
import { makeRewrite, reaches } from './.tifa/runtime/prefix'
import { routerHref, type Click } from './.tifa/runtime/html'
import { serve } from './.tifa/runtime/server'
import { setRouter } from './.tifa/runtime/call'
import { POST } from './app/store/mine/route.gen'
import { languagesOf, noteAlternates, pageLinks, startAlternates } from './.tifa/runtime/alternates'
import { headTags } from './.tifa/runtime/head'
import type { RouteResult } from './.tifa/runtime/data'

const tests: Array<[string, () => Promise<void>]> = []
const test = (name: string, fn: () => Promise<void>) => tests.push([name, fn])

function assert(condition: unknown, message: string): asserts condition {
  if (!condition) throw new Error(message)
}
if (!i18n) throw new Error('the app has no languages')
const languages = i18n

serve(routeTree, htmlAttributes)

// The first test, so that no test before it has handed the table of the build to the runtime: the
// server render has it on its own.
test('the language switch links to the page in each language of its area, in the server render', async () => {
  // Every page of the area has a version in each language, unless its Load set a list: Go sends the
  // list of the prefix swap (alternatesOf in server/alternates.go).
  const swap = (rest: string) => ({ site: 'https://s.test', default: 'zh-CN', list: [{ language: 'zh-CN', url: rest }, { language: 'en-US', url: '/en-US' + (rest === '/' ? '' : rest) }] })
  let html = await render('/en-US/store/cart', 'en-US', swap('/store/cart'))
  assert(switchOf(html) === 'zh-CN /store/cart true|en-US /en-US/store/cart true', switchOf(html))
  html = await render('/store', 'zh-CN', swap('/store'))
  assert(switchOf(html) === 'zh-CN /store true|en-US /en-US/store true', switchOf(html))
  // A page whose Load set a list without zh-CN: the switch goes to the home of the area in zh-CN.
  const only = { site: 'https://s.test', default: 'zh-CN', custom: true, list: [{ language: 'en-US', url: '/en-US/store/cart' }] }
  html = await render('/en-US/store/cart', 'en-US', only)
  assert(switchOf(html) === 'zh-CN /store false|en-US /en-US/store/cart true', switchOf(html))
  // A translated slug is the URL of its version.
  const own = { site: 'https://s.test', default: 'zh-CN', custom: true, list: [{ language: 'zh-CN', url: '/store/korb' }, { language: 'en-US', url: '/en-US/store/cart' }] }
  html = await render('/en-US/store/cart', 'en-US', own)
  assert(switchOf(html) === 'zh-CN /store/korb true|en-US /en-US/store/cart true', switchOf(html))
  // A page that fails with another status than 404 is still the page in each language: Go sends no
  // list for it, and the switch keeps the same page.
  for (const status of [403, 500]) {
    html = await render('/en-US/store/cart', 'en-US', undefined, { 'app/store/cart/route': { status, error: 'no' } })
    assert(switchOf(html) === 'zh-CN /store/cart true|en-US /en-US/store/cart true', `${status}: ${switchOf(html)}`)
  }
  // A page outside every area has no switch.
  html = await render('/projects', 'zh-CN')
  assert(html.includes('PAGE_PROJECTS') && switchOf(html) === '', switchOf(html))
})

// client loads url on a browser-side router for language, whose source records each call. The
// window records the documents the browser is sent to.
async function client(url: string, language: string, always = false) {
  const calls: string[] = []
  const assigned: string[] = []
  ;(globalThis as any).window = {
    location: { href: 'http://shop.test' + url, origin: 'http://shop.test', pathname: url.split('?')[0], assign: (u: string) => assigned.push(u) },
  }
  const router = createAppRouter(
    routeTree,
    async (u, id, slot): Promise<RouteResult> => {
      calls.push(`${id} ${u} [${slot.chain().join(',')}]${slot.preload ? ' preload' : ''}`)
      return { status: 200, data: id }
    },
    { history: createMemoryHistory({ initialEntries: [url] }), rewrite: makeRewrite({ ...languages, always }, language) },
  )
  await router.load()
  calls.length = 0
  return { router, calls, assigned }
}

const href = (router: any, to: string, search?: object) => router.buildLocation({ to, search }).publicHref

test('a router builds URLs with its own prefix, only for routes that have the language', async () => {
  assert(makeRewrite(languages, 'en-US').pathOnly === true, 'the prefix rewrite is not marked pathOnly')
  const en = (await client('/en-US/store', 'en-US')).router
  assert(href(en, '/store/cart') === '/en-US/store/cart', href(en, '/store/cart'))
  assert(href(en, '/store') === '/en-US/store', href(en, '/store'))
  assert(href(en, '/projects') === '/projects', href(en, '/projects'))
  assert(href(en, '/store/cart', { q: 'a b' }) === '/en-US/store/cart?q=a+b', href(en, '/store/cart', { q: 'a b' }))
  const zh = (await client('/store', 'zh-CN')).router
  assert(href(zh, '/store/cart') === '/store/cart', href(zh, '/store/cart'))
  assert(href(zh, '/projects') === '/projects', href(zh, '/projects'))
  const always = (await client('/zh-CN/store', 'zh-CN', true)).router
  assert(href(always, '/store/cart') === '/zh-CN/store/cart', href(always, '/store/cart'))
  assert(href(always, '/projects') === '/projects', href(always, '/projects'))
  assert(always.state.location.pathname === '/store', always.state.location.pathname)
})

// A Go route of an area, with a parameter or not, gets the prefix of the document's language when a
// router builds its URL, and one outside every area never does. The page of the blog area builds
// the three URLs for its feed link.
test('a router builds the URL of a Go route of an area with the prefix of its language', async () => {
  const urls = ['/blog/feed.xml', '/blog/items/7', '/blog/items/a%20b', '/status']
  const build = (router: any) => urls.map((url) => href(router, url)).join(' ')
  const zh = (await client('/blog', 'zh-CN')).router
  assert(build(zh) === '/blog/feed.xml /blog/items/7 /blog/items/a%20b /status', 'zh-CN: ' + build(zh))
  const en = (await client('/en-US/blog', 'en-US')).router
  assert(build(en) === '/en-US/blog/feed.xml /en-US/blog/items/7 /en-US/blog/items/a%20b /status', 'en-US: ' + build(en))
  const always = (await client('/zh-CN/blog', 'zh-CN', true)).router
  assert(build(always) === '/zh-CN/blog/feed.xml /zh-CN/blog/items/7 /zh-CN/blog/items/a%20b /status', 'always: ' + build(always))
})

test('a Go route of an area is never shown in place, in any language', async () => {
  const beforeLoad = (routeTree.options as { beforeLoad: (a: unknown) => void }).beforeLoad
  const leaves = (context: RouterContext, pathname: string, publicHref: string) => {
    try {
      beforeLoad({ context, location: { pathname, href: pathname, publicHref } })
    } catch (error) {
      assert(isRedirect(error), String(error))
      return (error as unknown as { options: { href: string; reloadDocument: boolean } }).options.reloadDocument === true
    }
    return false
  }
  // client() installs the window of the router it makes, so one router is used at a time.
  const en = await client('/en-US/blog', 'en-US')
  const enContext = en.router.options.context
  assert(leaves(enContext, '/blog/feed.xml', '/en-US/blog/feed.xml'), 'en-US feed')
  assert(leaves(enContext, '/blog/items/7', '/en-US/blog/items/7'), 'en-US item')
  await en.router.navigate({ href: '/en-US/blog/feed.xml' })
  assert(en.assigned.join() === '/en-US/blog/feed.xml' && en.calls.length === 0, `${en.assigned} ${en.calls}`)
  assert(reaches(en.router, '/en-US/blog/feed.xml') === false, 'en-US reaches its Go route in place')
  assert(reaches(en.router, '/en-US/blog') === true, 'en-US does not reach its page')
  const zh = await client('/blog', 'zh-CN')
  const zhContext = zh.router.options.context
  assert(leaves(zhContext, '/blog/feed.xml', '/blog/feed.xml'), 'zh-CN feed')
  assert(leaves(zhContext, '/blog/items/7', '/blog/items/7'), 'zh-CN item')
  assert(!leaves(enContext, '/blog', '/en-US/blog'), 'the page of the blog leaves the document')
  await zh.router.navigate({ href: '/blog/items/7' })
  assert(zh.assigned.join() === '/blog/items/7', zh.assigned.join())
  assert(reaches(zh.router, '/blog/items/7') === false, 'zh-CN reaches a Go route in place')
})

test('the server render builds the URLs of Go routes with the language of the document', async () => {
  const one = (html: string, name: string) => html.match(new RegExp(`<a[^>]*${name}[^>]*href="([^"]*)"`))?.[1] ?? html.match(new RegExp(`<a[^>]*href="([^"]*)"[^>]*${name}`))?.[1]
  for (const [url, language, prefix] of [['/blog', 'zh-CN', ''], ['/en-US/blog', 'en-US', '/en-US'], ['/blog', 'zh-CN', '']] as const) {
    const html = await render(url, language)
    assert(one(html, 'data-feed') === prefix + '/blog/feed.xml', `${language} feed: ${one(html, 'data-feed')}`)
    assert(one(html, 'data-item') === prefix + '/blog/items/7', `${language} item: ${one(html, 'data-item')}`)
    assert(one(html, 'data-status') === '/status', `${language} status: ${one(html, 'data-status')}`)
  }
})

// What the head of the blog page writes for its links, by the href each one has: a path no route
// claims, a Go route of the area, a page, a public file under the area, the bundle, an absolute URL, a
// URL with no host, an address with only a query or a hash, a version of a language, and the
// content of a meta, which is no link.
function headWants(prefix: string): Record<string, string> {
  return {
    '/blog/feed.xml': prefix + '/blog/feed.xml',
    '/blog/items/7?x=1#top': prefix + '/blog/items/7?x=1#top',
    '/blog': prefix + '/blog',
    '/store/logo.svg': '/store/logo.svg',
    '/assets/site.css': '/assets/site.css',
    '/status': '/status',
    'https://example.com/blog/feed.xml': 'https://example.com/blog/feed.xml',
    '//cdn.example.com/blog/feed.xml': '//cdn.example.com/blog/feed.xml',
    '#top': '#top',
    '?page=2': '?page=2',
  }
}

function assertLinks(where: string, links: Array<{ href?: string; hreflang?: string }>, prefix: string) {
  const want = headWants(prefix)
  const wanted = Object.entries(want).map(([from, to]) => to)
  const got = links.filter((l) => l.hreflang === undefined).map((l) => l.href)
  assert(JSON.stringify(got) === JSON.stringify(wanted), `${where}: ${JSON.stringify(got)}, want ${JSON.stringify(wanted)}`)
  // A link that names its language is left as written.
  assert(links.some((l) => l.hreflang === 'zh-CN' && l.href === '/blog'), `${where}: the hreflang link changed`)
}

test('the links of a head get the prefix of the language, in the browser after a navigation', async () => {
  for (const [url, language, always, prefix] of [
    ['/blog', 'zh-CN', false, ''],
    ['/en-US/blog', 'en-US', false, '/en-US'],
    ['/zh-CN/blog', 'zh-CN', true, '/zh-CN'],
  ] as const) {
    // The router starts on the store and goes to the blog, as a navigation does.
    const { router } = await client(url.replace('blog', 'store'), language, always)
    router.history.push(url)
    await router.load()
    const tags = pageLinks(router, () => language)(headTags(router.state.matches as never))
    const links = tags.filter((t) => t.tag === 'link').map((t) => t.attrs as { href?: string; hreflang?: string })
    assertLinks(`${language}${always ? ' always' : ''}`, links, prefix)
    const meta = tags.find((t) => t.tag === 'meta' && t.attrs.name === 'feed')
    assert(meta?.attrs.content === '/blog/feed.xml', 'the content of a meta changed')
  }
})

test('the links of a head get the prefix of the language, in the server render', async () => {
  for (const [url, language, prefix] of [['/blog', 'zh-CN', ''], ['/en-US/blog', 'en-US', '/en-US']] as const) {
    const html = await render(url, language)
    const links = [...html.matchAll(/<link ([^>]*)>/g)].map((m) => {
      const attrs: Record<string, string> = {}
      for (const a of m[1]!.matchAll(/([\w-]+)="([^"]*)"/g)) attrs[a[1]!] = a[2]!.replaceAll('&amp;', '&')
      return attrs
    })
    assertLinks(language, links.filter((l) => l.rel !== 'stylesheet' || l.href === '/assets/site.css'), prefix)
    assert(html.includes('<meta name="feed" content="/blog/feed.xml">'), `${language}: the content of a meta changed`)
  }
})

test('the data request sends the public URL, and the chain is the one of the plain path', async () => {
  const { router, calls } = await client('/en-US/store', 'en-US')
  router.history.push('/en-US/store/cart?x=1')
  await router.load()
  assert(calls.length > 0 && calls.every((c) => c.includes(' /en-US/store/cart?x=1 ')), JSON.stringify(calls))
  assert(calls.some((c) => c.includes('app/store/cart/route')), JSON.stringify(calls))
  assert(router.state.location.href === '/en-US/store/cart?x=1' || router.state.location.publicHref === '/en-US/store/cart?x=1', router.state.location.publicHref)
})

test('a route outside the area, or another language, leaves the document', async () => {
  const { router } = await client('/en-US/store', 'en-US')
  const beforeLoad = (routeTree.options as { beforeLoad: (a: unknown) => void }).beforeLoad
  const context = router.options.context
  const leaves = (pathname: string, publicHref: string) => {
    try {
      beforeLoad({ context, location: { pathname, href: pathname, publicHref } })
    } catch (error) {
      assert(isRedirect(error), String(error))
      const options = (error as unknown as { options: { href: string; reloadDocument: boolean } }).options
      assert(options.reloadDocument === true && options.href === publicHref, JSON.stringify(options))
      return true
    }
    return false
  }
  assert(leaves('/projects', '/projects'), '/projects stays in the document')
  assert(!leaves('/store/cart', '/en-US/store/cart'), '/store/cart leaves the document')
  assert(!leaves('/store/nope', '/en-US/store/nope'), 'a 404 inside the store leaves the document')
  const zh = await client('/projects', 'zh-CN')
  const zhContext = zh.router.options.context
  beforeLoad({ context: zhContext, location: { pathname: '/store/cart', href: '/store/cart', publicHref: '/store/cart' } })
  beforeLoad({ context: zhContext, location: { pathname: '/projects', href: '/projects', publicHref: '/projects' } })
  // A server render has nowhere to go.
  beforeLoad({ context: { ...context, browser: false }, location: { pathname: '/projects', href: '/projects', publicHref: '/projects' } })
})

test('a preload of a page outside the language asks for no data', async () => {
  const { router, calls } = await client('/en-US/store', 'en-US')
  await router.preloadRoute({ to: '/projects' as never })
  assert(calls.length === 0, JSON.stringify(calls))
  await router.preloadRoute({ to: '/store/cart' as never })
  assert(calls.length > 0 && calls.every((c) => c.includes(' /en-US/store/cart ') && c.endsWith(' preload')), JSON.stringify(calls))
})

test('a navigation to a page outside the area asks for a document load and no data', async () => {
  const { router, calls } = await client('/en-US/store', 'en-US')
  await router.navigate({ to: '/projects' as never }).catch(() => {})
  assert(!calls.some((c) => c.includes('app/projects')), JSON.stringify(calls))
})

test('a redirect of a Load to another language loads the document, to the same language navigates', async () => {
  const redirectTo = async (client_: Awaited<ReturnType<typeof client>>, location: string) => {
    const context: RouterContext = { ...client_.router.options.context, source: async () => ({ status: 303, location }) }
    const loading = load(context, 'app/store/route', { pathname: '/store', searchStr: '', publicHref: '/en-US/store' }, false)
    return Promise.race([loading.then(() => 'done', (error) => error), new Promise((resolve) => setTimeout(() => resolve('pending'), 20))])
  }
  const en = await client('/en-US/store', 'en-US')
  // A preload never leaves the page.
  const preloading = { ...en.router.options.context, source: async () => ({ status: 302, location: '/projects' }) } as RouterContext
  const dropped = await load(preloading, 'app/store/route', { pathname: '/store', searchStr: '', publicHref: '/en-US/store' }, true).then(() => undefined, (error) => error)
  assert(isRedirect(dropped) && en.assigned.length === 0, `preload: ${String(dropped)} ${en.assigned}`)
  assert((await redirectTo(en, '/store/cart')) === 'pending', 'an unprefixed URL is the default language')
  assert(en.assigned.join() === '/store/cart', en.assigned.join())
  en.assigned.length = 0
  const same = await redirectTo(en, '/en-US/store/cart')
  assert(isRedirect(same) && en.assigned.length === 0, `same language: ${String(same)} ${en.assigned}`)
  const zh = await client('/store', 'zh-CN')
  assert((await redirectTo(zh, '/en-US/store/cart')) === 'pending' && zh.assigned.join() === '/en-US/store/cart', zh.assigned.join())
  zh.assigned.length = 0
  assert(isRedirect(await redirectTo(zh, '/projects')) && zh.assigned.length === 0, 'projects from zh-CN')
})

// window.location.assign runs a javascript: address in the page, and redirect() does not look at
// the protocol of its href, so a redirect that is not to http, https or a path is an error.
test('a redirect of a Load to an address that is not a web page is an error', async () => {
  const en = await client('/en-US/store', 'en-US')
  for (const location of ['javascript:window.__pwned=true', 'JaVaScRiPt:1', 'data:text/html,x', ' javascript:1', 'java\tscript:1']) {
    for (const preload of [false, true]) {
      const context: RouterContext = { ...en.router.options.context, source: async () => ({ status: 302, location }) }
      const error = await load(context, 'app/store/route', { pathname: '/store', searchStr: '', publicHref: '/en-US/store' }, preload).then(() => undefined, (e) => e)
      assert(error instanceof Error && !isRedirect(error) && /not an http or https URL/.test(error.message), `${location} preload ${preload}: ${String(error)}`)
    }
  }
  assert(en.assigned.length === 0, en.assigned.join())
})

test('navigate and preload with an href of another language load that document', async () => {
  const { router, calls, assigned } = await client('/en-US/store', 'en-US')
  for (const href of ['/store/cart', '/zh-CN/store/cart', '/projects']) {
    await router.navigate({ href } as never)
    await router.preloadRoute({ href } as never)
  }
  assert(assigned.join() === '/store/cart,/zh-CN/store/cart,/projects', assigned.join())
  assert(calls.length === 0, JSON.stringify(calls))
  assert(router.history.location.href === '/en-US/store', router.history.location.href)
  assigned.length = 0
  // Node's TanStack does not commit a navigation by href (test/e2e checks the browser): here only
  // the decision is checked, a URL of this language is not sent to a document load.
  await router.navigate({ href: '/en-US/store/cart' } as never)
  assert(assigned.length === 0, assigned.join())
  const zh = await client('/store', 'zh-CN')
  await zh.router.navigate({ href: '/en-US/store/cart' } as never)
  assert(zh.assigned.join() === '/en-US/store/cart', zh.assigned.join())
})

test('the home URL of a language has no trailing slash, and a trailing slash is redirected away', async () => {
  // The fixture has no area at the root. With every route in the area, the home URL is /en-US.
  const all = Object.fromEntries(Object.keys((await client('/en-US/store', 'en-US')).router.routesById).map((id) => [id, ['zh-CN', 'en-US']]))
  const home = createAppRouter(routeTree, async (): Promise<RouteResult> => ({ status: 200, data: null }), {
    history: createMemoryHistory({ initialEntries: ['/en-US/store'] }),
    rewrite: makeRewrite({ ...languages, routes: all }, 'en-US'),
  })
  assert(href(home, '/') === '/en-US', href(home, '/'))
  for (const [url, language, location] of [['/en-US/store/', 'en-US', '/en-US/store'], ['/store/', 'zh-CN', '/store'], ['/en-US/', 'en-US', '/en-US']]) {
    globalThis.renderResult = undefined
    globalThis.startRender(JSON.stringify({ url, buildId: 'b1', data: {}, language }))
    for (let i = 0; i < 1000 && globalThis.renderResult === undefined; i++) await new Promise((resolve) => setTimeout(resolve, 0))
    const result = globalThis.renderResult ?? ''
    assert(result.includes(`"location":"${location}"`), `${url}: ${result.slice(0, 200)}`)
  }
})

test('a prefix the route has no language for matches no route', async () => {
  const { router } = await client('/en-US/projects', 'en-US')
  assert(router.state.location.pathname === '/en-US/projects', router.state.location.pathname)
  for (const url of ['/en-US/projects', '/zh-CN/projects']) {
    globalThis.renderResult = undefined
    globalThis.startRender(JSON.stringify({ url, buildId: 'b1', data: {}, language: 'en-US', error: { status: 404, message: 'Not Found' } }))
    for (let i = 0; i < 1000 && globalThis.renderResult === undefined; i++) await new Promise((resolve) => setTimeout(resolve, 0))
    const result = globalThis.renderResult ?? ''
    assert(result.startsWith('<') && !result.includes('PAGE_PROJECTS'), `${url}: ${result.slice(0, 200)}`)
  }
})

test('reaches tells which URLs the document can show', async () => {
  const { router } = await client('/en-US/store', 'en-US')
  const want: Array<[string, boolean]> = [
    ['/en-US/store/cart?x=1', true],
    ['/store/cart', false],
    ['/zh-CN/store/cart', false],
    ['/projects', false],
    ['/en-US/projects', false],
  ]
  for (const [url, ok] of want) assert(reaches(router, url) === ok, `en-US ${url}`)
  const zh = (await client('/store', 'zh-CN')).router
  for (const [url, ok] of [['/store/cart', true], ['/projects', true], ['/zh-CN/store', true], ['/en-US/store', false]] as Array<[string, boolean]>)
    assert(reaches(zh, url) === ok, `zh-CN ${url}`)
})

class Node {
  constructor(readonly tag: string, readonly attributes: Record<string, string> = {}, readonly parent: Node | null = null) {}
  getAttribute(name: string) { return Object.hasOwn(this.attributes, name) ? this.attributes[name] : null }
  hasAttribute(name: string) { return Object.hasOwn(this.attributes, name) }
  closest(): Node | null {
    for (let node: Node | null = this; node !== null; node = node.parent) if (node.tag === 'a' && node.hasAttribute('href')) return node
    return null
  }
  contains(other: Node) {
    for (let node: Node | null = other; node !== null; node = node.parent) if (node === this) return true
    return false
  }
}
;(globalThis as { Element?: unknown }).Element = Node
const plain: Click = { button: 0, defaultPrevented: false, ctrlKey: false, metaKey: false, shiftKey: false, altKey: false }

test('a link inside <HTML> is followed with its prefix, and only in the language of the page', async () => {
  const ask = (router: any, link: string) => {
    ;(globalThis as any).location = new URL('http://shop.test' + (router.state.location.publicHref ?? '/'))
    ;(globalThis as any).document = { baseURI: 'http://shop.test/' }
    const container = new Node('article')
    const a = new Node('a', { href: link }, container)
    return routerHref(router, container as unknown as Element, a as unknown as EventTarget, plain)
  }
  const en = (await client('/en-US/store', 'en-US')).router
  assert(ask(en, '/en-US/store/cart?x=1#a') === '/en-US/store/cart?x=1#a', 'own prefix')
  for (const link of ['/store/cart', '/zh-CN/store/cart', '/projects', '/en-US/projects'])
    assert(ask(en, link) === null, `en-US ${link}`)
  const zh = (await client('/store', 'zh-CN')).router
  assert(ask(zh, '/store/cart') === '/store/cart' && ask(zh, '/projects') === '/projects', 'zh-CN')
  assert(ask(zh, '/en-US/store/cart') === null, 'zh-CN to en-US')
})

test('a handler function calls the URL with the prefix of the page', async () => {
  const { router, assigned } = await client('/en-US/store', 'en-US')
  const requests: string[] = []
  ;(globalThis as any).document = {}
  globalThis.fetch = (async (url: string) => {
    requests.push(url)
    return Response.json({ redirect: '/projects', status: 303 }, { headers: { 'X-Tifa-Redirect': '303' } })
  }) as typeof fetch
  setRouter(router as never, () => 'b1')
  await POST()
  assert(requests.join() === '/en-US/store/mine', requests.join())
  // The redirect goes to a URL of the default language: a document load.
  assert(assigned.join() === 'http://shop.test/projects', assigned.join())
  ;(globalThis as any).window.location.pathname = '/store'
  requests.length = 0
  await POST()
  assert(requests.join() === '/store/mine', requests.join())
})

test('a page of another language gets the versions its Load set, from the document and from a data request', async () => {
  const { router } = await client('/en-US/store', 'en-US')
  const tags = () =>
    pageLinks(router, () => 'en-US')([])
      .map((t) => `${t.attrs.hreflang ?? t.attrs.rel} ${t.attrs.href}`)
      .join('|')
  startAlternates({ site: 'https://s.test', default: 'zh-CN', list: [{ language: 'zh-CN', url: '/store/laden' }, { language: 'en-US', url: '/en-US/store' }] }, router, i18n)
  assert(tags().includes('zh-CN https://s.test/store/laden'), `the document's list: ${tags()}`)
  noteAlternates('/en-US/store/cart?x=1', { list: [{ language: 'zh-CN', url: '/store/korb' }, { language: 'en-US', url: '/en-US/store/cart' }] })
  router.history.push('/en-US/store/cart?x=1#top')
  await router.load()
  assert(tags().includes('zh-CN https://s.test/store/korb') && tags().includes('canonical https://s.test/en-US/store/cart'), `the list of a data request: ${tags()}`)
})

// One VM renders one language after another: the prefix of a render is never the one before.
async function render(url: string, language: string, alternates?: object, results: object = {}): Promise<string> {
  globalThis.renderResult = undefined
  const data = { 'app/store/route': { status: 200, text: 0 }, 'app/store/cart/route': { status: 200, text: 0 }, 'app/projects/route': { status: 200, text: 0 }, ...results }
  globalThis.startRender(JSON.stringify({ url, buildId: 'b1', data, language, alternates }), '"x"')
  for (let i = 0; i < 1000 && globalThis.renderResult === undefined; i++) await new Promise((resolve) => setTimeout(resolve, 0))
  const result = globalThis.renderResult ?? ''
  assert(result.startsWith('<'), `${url}: ${result.slice(0, 300)}`)
  return result
}

test('one VM renders zh-CN, en-US and zh-CN in a row', async () => {
  const runs: Array<[string, string, string]> = [
    ['/store', 'zh-CN', 'href="/store/cart"'],
    ['/en-US/store', 'en-US', 'href="/en-US/store/cart"'],
    ['/store', 'zh-CN', 'href="/store/cart"'],
    ['/en-US/store?x=1', 'en-US', 'href="/en-US/store/cart"'],
  ]
  for (const [url, language, want] of runs) {
    const html = await render(url, language)
    assert(html.includes('PAGE_STORE') && !html.includes('Page not found'), `${url}: not the store page`)
    assert(html.includes(want) && html.includes('href="/projects"'), `${url} lacks ${want}:\n${html}`)
    assert(html.includes(`"language":"${language}"`) || html.includes(language), `${url}: no language`)
  }
  const projects = await render('/projects', 'zh-CN')
  assert(projects.includes('PAGE_PROJECTS') && projects.includes('href="/store/cart"'), 'projects')
})

test('a query spelled another way than the router writes it is rendered, not redirected', async () => {
  // The router writes / and a space as + in a query: a request that escapes them is the same URL.
  for (const [url, language] of [
    ['/store?next=%2Fprojects%2Fa&q=a%20b', 'zh-CN'],
    ['/en-US/store?next=%2Fa', 'en-US'],
    ['/projects?next=%2Fa', 'zh-CN'],
  ])
    await render(url, language)
})

// browserAt puts a window at url: an address bar and the history entries the browser keeps, which
// the router reads through browserHistory. It returns the URLs written to the history.
function browserAt(url: string) {
  const at = new URL(url, 'http://shop.test')
  const written: string[] = []
  const write = function (this: { state: unknown }, state: unknown, _title: string, href?: string) {
    this.state = state
    if (href !== undefined) written.push(href)
  }
  ;(globalThis as any).window = {
    origin: at.origin,
    location: { href: at.href, origin: at.origin, pathname: at.pathname, search: at.search, hash: at.hash, assign() {} },
    history: { state: null, length: 1, pushState: write, replaceState: write },
    document: { baseURI: at.href },
    addEventListener() {},
    removeEventListener() {},
  }
  return written
}

// mounted is what TanStack's Transitioner compares when it mounts in the browser at url: the public
// URL of the location the router reads, and the one it builds for that location. When they differ
// it replaces the address bar with the built one and loads the page again.
function mounted(url: string, language: string, always = false) {
  const written = browserAt(url)
  const router = createAppRouter(routeTree, async (): Promise<RouteResult> => ({ status: 200, data: null }), {
    history: browserHistory(),
    rewrite: makeRewrite({ ...languages, always }, language),
  })
  router.updateLatestLocation()
  const location = router.latestLocation
  const built = router.buildLocation({ to: location.pathname, search: true, params: true, hash: true, state: true, _includeValidateSearch: true } as never)
  router.history.destroy()
  return { read: location.publicHref, built: built.publicHref, search: location.search, written }
}

test('a query spelled another way than the router writes it is the URL the router builds, under a prefix', async () => {
  // %20 for +, %2F for /, an empty value, a key given twice around another.
  for (const [url, language, always] of [
    ['/en-US/store?q=x&utm=a%20b', 'en-US', false],
    ['/en-US/store?utm=a%2Fb', 'en-US', false],
    ['/en-US/store?a=1&b=&a=%2F2#top', 'en-US', false],
    ['/store?next=%2Fprojects&q=a%20b', 'zh-CN', false],
    ['/projects?next=%2Fa', 'zh-CN', false],
    ['/zh-CN/store?q=a%20b&q=c', 'zh-CN', true],
  ] as Array<[string, string, boolean]>) {
    const { read, built, written } = mounted(url, language, always)
    assert(read === built, `${url}: the router reads ${read} and builds ${built}`)
    assert(written.length === 0, `${url}: wrote ${written.join()}`)
  }
  const { search } = mounted('/en-US/store?a=1&b=&a=%2F2&c=a%20b', 'en-US')
  assert(JSON.stringify(search) === '{"a":["1","/2"],"b":"","c":"a b"}', JSON.stringify(search))
  // A path the router spells another way still goes to its own spelling.
  const path = mounted('/en-US/%73tore?q=a%20b', 'en-US')
  assert(path.read === '/en-US/%73tore?q=a+b' && path.built === '/en-US/store?q=a+b', `${path.read} ${path.built}`)
})

test('the address bar is sorted by name under a prefix, with every parameter kept', async () => {
  // browserHistory gives the router the query in its order already, so the browser hands cleanAddress
  // the query of the address bar itself.
  const clean = (url: string) => {
    const written = browserAt(url)
    const router = createAppRouter(routeTree, async (): Promise<RouteResult> => ({ status: 200, data: null }), {
      history: browserHistory(),
      rewrite: makeRewrite(languages, 'en-US'),
    })
    cleanAddress(router, (globalThis as any).window.location.search)
    // The history writes to the address bar in a microtask, or at once when flushed.
    router.history.flush()
    router.history.destroy()
    return written
  }
  const out = clean('/en-US/store?utm=mail&q=a%20b#top')
  assert(out.join() === '/en-US/store?q=a+b&utm=mail#top', `wrote ${out.join()}`)
  const kept = clean('/en-US/store?q=a%20b&utm=mail')
  assert(kept.length === 0, `wrote ${kept.join()} for an address in order`)
})

// The language switch of the root Layout, by language: its href and whether it is the page itself.
function switchOf(html: string): string {
  return [...html.matchAll(/<a data-switch="([^"]*)" data-same="([^"]*)" href="([^"]*)"/g)].map((m) => `${m[1]} ${m[3]} ${m[2]}`).join('|')
}

test('the language switch links to the page in each language of its area, in the browser', async () => {
  const at = async (url: string, language: string, always = false) => {
    const { router } = await client(url, language, always)
    return languagesOf(router, language, undefined)
      .map((l) => `${l.language} ${l.url} ${l.samePage}`)
      .join('|')
  }
  // The data of a navigation to the cart in an earlier test set a list of its own: a later answer of {} drops it.
  noteAlternates('/en-US/store/cart', {})
  let got = await at('/en-US/store/cart', 'en-US')
  assert(got === 'zh-CN /store/cart true|en-US /en-US/store/cart true', got)
  // With i18n.prefix: always, which the table of the build says.
  const { router: zh } = await client('/zh-CN/store/cart', 'zh-CN', true)
  startAlternates(undefined, zh, { ...languages, always: true })
  got = languagesOf(zh, 'zh-CN', undefined).map((l) => `${l.language} ${l.url} ${l.samePage}`).join('|')
  startAlternates(undefined, zh, languages)
  assert(got === 'zh-CN /zh-CN/store/cart true|en-US /en-US/store/cart true', got)
  // A list of its own without zh-CN, from the data of a navigation.
  const { router } = await client('/en-US/store', 'en-US')
  noteAlternates('/en-US/store/cart', { list: [{ language: 'en-US', url: '/en-US/store/cart' }] })
  router.history.push('/en-US/store/cart')
  await router.load()
  got = languagesOf(router, 'en-US', undefined).map((l) => `${l.language} ${l.url} ${l.samePage}`).join('|')
  assert(got === 'zh-CN /store false|en-US /en-US/store/cart true', got)
  // A path of the area that no page has: the other language goes to the home of the area.
  got = await at('/en-US/store/nope', 'en-US')
  assert(got === 'zh-CN /store false|en-US /en-US/store/nope true', got)
  // A page that fails with another status than 404 is still the page in each language.
  for (const status of [403, 500]) {
    ;(globalThis as any).window = { location: { href: 'http://shop.test/en-US/store/cart', origin: 'http://shop.test', pathname: '/en-US/store/cart', assign: () => {} } }
    const failing = createAppRouter(routeTree, async (_u, id): Promise<RouteResult> => (id === 'app/store/cart/route' ? { status, error: 'no' } : { status: 200, data: id }), {
      history: createMemoryHistory({ initialEntries: ['/en-US/store/cart'] }),
      rewrite: makeRewrite(languages, 'en-US'),
    })
    await failing.load()
    got = languagesOf(failing, 'en-US', undefined).map((l) => `${l.language} ${l.url} ${l.samePage}`).join('|')
    assert(got === 'zh-CN /store/cart true|en-US /en-US/store/cart true', `${status}: ${got}`)
  }
  // The URLs are escaped as Go writes them, so the server render and the browser agree.
  got = await at('/en-US/store/a%20b/%E4%BD%A0', 'en-US')
  assert(got === 'zh-CN /store false|en-US /en-US/store/a%20b/%E4%BD%A0 true', got)
  got = await at('/projects', 'zh-CN')
  assert(got === '', got)
})

let failed = 0
for (const [name, fn] of tests) {
  try {
    await fn()
    console.log(`ok   ${name}`)
  } catch (error) {
    failed++
    console.log(`FAIL ${name}\n${error instanceof Error ? error.stack : error}`)
  }
}
if (failed > 0) throw new Error(`${failed} of ${tests.length} tests failed`)
