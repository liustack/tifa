// The driver: tifa runs it as a file, .tifa/driver-*/driver.mjs, in the application root to use the
// application's own Vite. It reads one JSON request per line from stdin and writes one JSON
// answer per line to a connection on the loopback interface, so that what Vite and its plugins
// print on stdout and stderr stays apart from the answers. tifa listens on 127.0.0.1 and passes
// the address in TIFA_DRIVER_ADDR and a secret in TIFA_DRIVER_TOKEN: the first thing the driver
// sends on the connection is the token and a newline, which tells tifa it is the driver. A file
// descriptor would do on Unix, and Windows cannot pass one to Node.
//
// Every answer is {id, error} or {id, ...result}.
//
// Requests:
//
//	{op: "exports", files}       the names each TypeScript or JavaScript file exports
//	{op: "foreign", files}       the module names each file imports, its directives, the names it
//	                             exports with the kind of value, its calls of imported
//	                             functions, and the <title> and <meta> it writes as JSX outside an
//	                             <svg>, each with line and column, for tifa check
//	{op: "htmlLang", files}      where each file sets lang in an htmlAttributes object it writes out:
//	                             the htmlAttributes of the exported documentHead of a Layout, or those a
//	                             head returns, as {line, column} of the lang key
//	{op: "client"}               builds the browser bundle, answers with modules, the files
//	                             the build read outside node_modules, and incomplete, why those
//	                             are not all of them or '' (see watchedBuilds)
//	{op: "ssr", assets, minify}  builds the SSR bundle, assets is the value of __TIFA_ASSETS__.
//	                             The SSR bundle is always a production build: in a process
//	                             whose NODE_ENV is not production, such as the one of the dev
//	                             server, it is built on a worker thread with its own NODE_ENV.
//	                             There it answers with styles, the tags that link the
//	                             stylesheets the bundle imports from the dev server,
//	                             stylesheets, their files, and plainStyles, whether the bundle
//	                             takes every stylesheet for its side effect alone, see
//	                             devStyles. Both
//	                             answer with modules and incomplete, as client does
//	{op: "ssrGraph", changed}    tifa dev with the module runner (dev.ssr: runner), in place of
//	                             ssr: brings the ssr environment of the dev server up to date for
//	                             the dev VMs of the app, which import its modules through the
//	                             runner endpoint (see runnerEndpoint). It drops the modules of the
//	                             files changed, transforms every module the server render reaches
//	                             and waits for the dependency optimizer, see ssrGraph. It answers
//	                             with ids, the modules whose code changed, epoch, styles,
//	                             stylesheets, plainStyles, modules and warnings
//	{op: "styles", files}        transforms each stylesheet of files, absolute paths, in the client
//	                             environment of the dev server, as the browser gets it, and fails
//	                             with the error of the first that does not transform
//	{op: "serve", pollFiles, runner}
//	                             starts the dev server on 127.0.0.1 and a port the system gives
//	                             it, which its restarts keep, answers with port and head, the
//	                             tags that load Vite's client and the React refresh runtime. With
//	                             pollFiles it then restarts with a watcher that polls, unless the
//	                             watcher uses FSEvents. With runner the ssr environment of the dev
//	                             server serves the dev VMs of the app (see ssrGraph), and the answer
//	                             has runner too, the address and token of the runner endpoint
//	{op: "content", alone, command, partial}
//	                             converts the Markdown of the content collections with the tifa
//	                             plugin of the running dev server, see markdownPlugin. With alone,
//	                             for an app without pages, with the plugin of the Vite config and
//	                             no bundle or server, command naming the tifa command. With
//	                             partial the entries are the ones tifa dev converts again, and the
//	                             bodies of the others stay
//	{op: "pollFiles"}            makes the running dev server's watcher poll, unless it uses
//	                             FSEvents, and answers with polling and fsEvents
//	{op: "script", dir, file, plugin, format}
//	                             builds file in dir alone like an SSR bundle, with the SSR part
//	                             of the tifa plugin at the path plugin and no Vite config, and
//	                             answers with its code and the modules in it. format, when set,
//	                             replaces the bundle's esm. go generate ./js builds the SSR host
//	                             patches this way, as an iife
//
// tifa sets NODE_ENV: production for tifa build, development for tifa dev.
//
// Between answers, the driver writes notices:
//
//	{notice: "changed", file}    a file outside the root that the dev server's watcher saw
//	                             added, changed or removed. tifa dev watches the root itself
//	{notice: "restarted"}        the dev server restarted, or tried to, and no other restart
//	                             runs. A file outside the root may have changed meanwhile
//
// tifa passes the close timeout in milliseconds as the only argument. The driver closes when
// stdin ends: it lets the request it runs, the SSR worker and its output finish, and after the
// close timeout stops and exits, which also ends a request that still runs. So a plugin that never
// ends does not keep the driver and Vite's dev server alive after tifa is gone.
import crypto from 'node:crypto'
import fs from 'node:fs'
import http from 'node:http'
import net from 'node:net'
import os from 'node:os'
import path from 'node:path'
import readline from 'node:readline'
import { fileURLToPath, pathToFileURL } from 'node:url'
import { Worker } from 'node:worker_threads'

const closeTimeout = Number(process.argv[2])
if (!(closeTimeout > 0)) throw new Error(`the close timeout ${process.argv[2]} is not a number of milliseconds`)

// Connects to tifa. The address and the token leave the environment, which Vite and its plugins
// hand on to the programs they start.
const channel = await new Promise((resolve, reject) => {
  const [host, port] = process.env.TIFA_DRIVER_ADDR.split(':')
  const token = process.env.TIFA_DRIVER_TOKEN
  delete process.env.TIFA_DRIVER_ADDR
  delete process.env.TIFA_DRIVER_TOKEN
  const socket = net.connect({ host, port: Number(port) }, () => {
    socket.setNoDelay(true)
    socket.write(token + '\n')
    socket.off('error', reject)
    resolve(socket)
  })
  socket.once('error', reject)
})
// tifa closed its end, which it does only when it is gone or has ended the driver, and stdin ends
// too: the close that stdin starts stops Vite's dev server before the process exits. An answer that
// cannot be written is lost with the reader.
channel.on('error', () => {})
const answer = (value) => channel.write(JSON.stringify(value) + '\n')
// finish sends what is written and closes the connection, before process.exit may drop it.
const finish = () => (channel.destroyed ? Promise.resolve() : new Promise((resolve) => channel.end(resolve)))

// takeWarnings returns the warnings the tifa plugin of this thread printed since the last call, see
// warningsPlugin in js/vite/plugin.js. The worker thread of the SSR build runs its source text, so it
// is passed to it with the other helpers.
function takeWarnings() {
  return (globalThis[Symbol.for('tifa.warnings')] ??= []).splice(0)
}

// Vite 8 needs Node 20.19, 22.12 or later. On an older Node it fails with a syntax or import error
// from inside Vite, so the driver says what is wrong before it loads Vite.
const [nodeMajor, nodeMinor] = process.versions.node.split('.').map(Number)
if (!(nodeMajor > 22 || (nodeMajor === 22 && nodeMinor >= 12) || (nodeMajor === 20 && nodeMinor >= 19))) {
  answer({ id: 0, error: `tifa needs Node 20.19, 22.12 or later to run Vite, found Node ${process.versions.node}` })
  await finish()
  process.exit(0)
}

let vite
try {
  vite = await import('vite')
} catch (err) {
  const missing = err?.code === 'ERR_MODULE_NOT_FOUND' && String(err.message).includes("'vite'")
  answer({
    id: 0,
    error: missing
      ? 'Vite is not installed in the application, install it with:\n\tpnpm add -D vite @vitejs/plugin-react'
      : `loading Vite: ${message(err)}`,
  })
  await finish()
  process.exit(0)
}
answer({ id: 0, version: vite.version })

const root = process.cwd()
const realRoot = fs.realpathSync(root)
let server = null
let listening = false // server.listen returned
let ssrWorker = null // builds the SSR bundle when this process is not a production one
let runner = null // the runner endpoint, when the dev VMs of the app import from the dev server
const retiring = new Set() // the closes of the SSR workers that replaceSSRWorker replaced
let watched = null // what records returns
// records returns record of watchedBuilds for the builds of this thread.
const records = () => (watched ??= watchedBuilds(import.meta.resolve('vite')))

// restarts follows the restarts of the dev server, whoever starts them: Vite after a change to
// its config or a .env file, the watcher running out of watches, and tifa. A restart creates a
// new server and then closes the environments of the old one, so loading a module there fails
// meanwhile. The SSR build waits for a restart that runs, and runs again after one that came in
// between and made it fail, see devLoad and ops.ssr. begun counts the restarts that began.
//
// A restart that fails to create the new server keeps the old one. One whose new server cannot
// listen, because another program took the port, leaves no server listening: failed holds its
// error until a restart works, and pollFiles tries again.
//
// The new server's watcher knows nothing of the files outside the root that the old one watched,
// and a file there that changed while the servers changed hands has no event. So once no restart
// runs, whether the restarts worked or not, the driver gives the watcher the files outside the
// root that the old ones watched, and writes the notice restarted: tifa dev then builds the SSR
// bundle again. outside collects those files while restarts run. A file deleted before or during
// a restart goes too: the watcher stops listing a file once it is deleted, but goes on watching
// for it, and an import of it stays broken until it comes back. chokidar watches a path that does
// not exist yet, so the new watcher is given those as well.
const restarts = { running: null, begun: 0, failed: null, outside: new Set() }
// goneOutside holds the files outside the root that the watcher saw deleted and not added since.
const goneOutside = new Set()

// trackRestart runs restart, a restart of the dev server, as one of restarts, and returns what
// restart returns.
function trackRestart(restart) {
  restarts.begun++
  for (const file of watchedOutside()) restarts.outside.add(file)
  for (const file of goneOutside) restarts.outside.add(file)
  const run = restart()
  const tracked = run
    .then(
      () => {
        restarts.failed = null
      },
      (err) => {
        restarts.failed = err
      },
    )
    .finally(async () => {
      if (restarts.running !== tracked) return
      restarts.running = null
      const files = [...restarts.outside]
      restarts.outside.clear()
      if (files.length > 0) await watchFiles(server.watcher, files)
      answer({ notice: 'restarted' })
    })
  restarts.running = tracked
  return run
}

// restartsDone returns once no restart of the dev server runs.
async function restartsDone() {
  while (restarts.running) await restarts.running
}

// The dev server's watcher polls once tifa asks for it or the watcher runs out of watches. The
// wish stays in devState.pollFiles: from then on the tifa plugin adds usePolling to the config of
// every dev server Vite creates, also when Vite restarts on its own. switching is the restart
// that makes the watcher poll, while it runs. Whether it worked is read from the watcher and from
// restarts.failed: the next call tries again.
const polling = { switching: null, warned: false }

const watcherPolls = () => server?.watcher.options.usePolling === true
const watcherUsesFSEvents = () => server?.watcher.options.useFsEvents === true

// pollFiles makes the dev server's watcher poll, and returns once it does or the restart failed.
// It does not throw: it prints why a restart failed.
function pollFiles() {
  devState.pollFiles = true
  if (!listening) return Promise.resolve() // serve restarts the server once it listens
  polling.switching ??= (async () => {
    try {
      await restartsDone() // a restart that runs may have read the config before the wish
      if (!watcherPolls() || restarts.failed) await server.restart()
      if (!watcherPolls()) {
        logger.warn("Vite's dev server did not restart with a watcher that polls, it tries again at the next error of its watcher")
      }
    } catch (err) {
      logger.error(
        `Vite's dev server did not restart: ${message(err)}\n` +
          'It tries again at the next error of its watcher, or when Vite restarts after a change to its config',
      )
    } finally {
      polling.switching = null
    }
  })()
  return polling.switching
}

// outOfWatches handles a watcher that reports running out of inotify watches (ENOSPC) or file
// descriptors (EMFILE, ENFILE): the watcher goes on without the paths the system refused, so the
// dev server switches to a watcher that polls, which takes neither, and nobody has to raise a
// system limit. This holds for a watcher that uses FSEvents too.
function outOfWatches(err) {
  if (!polling.warned) {
    polling.warned = true
    logger.warn(`${err.code}: the system ran out of file watches, so Vite's dev server restarts and polls the files for changes`)
  }
  pollFiles()
}

// scans tells when a watcher of the dev server has read the files it was given. Vite does not wait
// for that: a restart ends while the new chokidar watcher still reads the application root in the
// background, and its ready event comes early whenever a path Vite gave it does not exist, such as
// a .env file (chokidar 3 counts such a path twice). A file the watcher has not reached has no
// baseline yet, so an edit before it is lost: with the files polled, the stat the first poll
// compares with is taken when the watcher gets to the file, and a module Vite served before is
// never invalidated. Nothing public says when the reading ends, so the driver counts the paths
// chokidar is reading, which are the calls of _addToNodeFs of its Node file system handler: a path
// that is a directory counts until all it holds is read, as it starts the reading of its files
// before it ends. trackWatchers finds that handler before the first dev server makes its watcher,
// so every watcher is counted. A watcher that uses FSEvents (macOS) has nothing to count: it
// watches the root as a whole.
const scans = new WeakMap() // watcher -> { pending, idle }, idle holds the waiting calls of scanned
let scansTracked = false

function scanState(watcher) {
  let state = scans.get(watcher)
  if (!state) scans.set(watcher, (state = { pending: 0, idle: [] }))
  return state
}

// trackScans starts counting the reads of the watchers created from now on. It gets the class of
// the Node file system handler from a watcher of its own that uses no FSEvents, as the one of the
// dev server may. It returns whether chokidar looks as expected.
function trackScans(watcher) {
  const proto = watcher._nodeFsHandler && Object.getPrototypeOf(watcher._nodeFsHandler)
  if (typeof proto?._addToNodeFs !== 'function') return false
  if (scansTracked) return true
  scansTracked = true
  const read = proto._addToNodeFs
  proto._addToNodeFs = async function (...args) {
    const state = scanState(this.fsw)
    if (state) state.pending++
    try {
      return await read.apply(this, args)
    } finally {
      if (state && --state.pending === 0) setImmediate(() => state.pending === 0 && state.idle.splice(0).forEach((wake) => wake()))
    }
  }
  return true
}

// trackWatchers runs trackScans on the watcher of a dev server made for it alone, with no config
// and no plugins, on an empty folder, before the first real dev server makes its watcher: Vite
// keeps its chokidar to itself, so a watcher is the only way to its Node file system handler. It
// takes about 10 ms. It reports whether the reading of watchers is counted.
async function trackWatchers() {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'tifa-watch-'))
  let probe = null
  try {
    probe = await vite.createServer({
      configFile: false,
      envFile: false,
      root: dir,
      logLevel: 'silent',
      plugins: [],
      optimizeDeps: { noDiscovery: true, include: [] },
      server: { middlewareMode: true, ws: false, watch: { useFsEvents: false } },
    })
    return trackScans(probe.watcher)
  } catch {
    return false
  } finally {
    await probe?.close()
    fs.rmSync(dir, { recursive: true, force: true })
  }
}

// scanned returns once watcher has read the files it was given, and the files that appeared meanwhile.
// The tifa plugin holds the requests of the dev server back until then.
function scanned(watcher) {
  const state = scans.get(watcher)
  if (!state || state.pending === 0) return Promise.resolve()
  return new Promise((resolve) => state.idle.push(resolve))
}

// What the tifa plugin and the driver share, see devState in js/vite/plugin.js.
const devState = (globalThis[Symbol.for('tifa.dev')] ??= {})
Object.assign(devState, { pollFiles: false, changed: changedOutside, restart: trackRestart, outOfWatches, scanned })

// logger prints Vite's warnings and errors. Its progress and file lists are left out, and so is
// the line that says a build failed, as the error goes back to tifa, which prints it.
const logger = vite.createLogger('warn', { allowClearScreen: false })
const logError = logger.error
logger.error = (msg, options) => {
  // outOfWatches says once that the watcher polls when the system runs out of watches.
  if (/file watcher error: .*\b(?:ENOSPC|EMFILE|ENFILE)\b/.test(msg)) return
  if (!/Build failed in /.test(msg)) logError(msg, options)
}

// langKeys returns the offsets of the lang keys of the object literals a program writes out as
// htmlAttributes: the value of the htmlAttributes key of the exported documentHead, and of a
// property named htmlAttributes inside the exported head. A name for the object, a spread, a computed key or a head exported under
// another name is out of reach of a static read, and tifa fails the render that sets lang there. An
// object of the page's own that has such a property is no head.
function langKeys(program) {
  const offsets = []
  const keyName = (property) => {
    if (property.type !== 'Property' || property.computed) return undefined
    return property.key.type === 'Identifier' ? property.key.name : property.key.value
  }
  const literal = (node) => {
    while (node && (node.type === 'TSAsExpression' || node.type === 'TSSatisfiesExpression' || node.type === 'TSNonNullExpression' || node.type === 'ParenthesizedExpression'))
      node = node.expression
    return node?.type === 'ObjectExpression' ? node : undefined
  }
  const check = (node) => {
    for (const property of literal(node)?.properties ?? [])
      if (typeof keyName(property) === 'string' && keyName(property).toLowerCase() === 'lang') offsets.push(property.start)
  }
  const walk = (node, exported, head) => {
    if (Array.isArray(node)) return node.forEach((child) => walk(child, exported, head))
    if (node === null || typeof node !== 'object') return
    if (node.type === 'ExportNamedDeclaration') exported = true
    else if (node.type !== 'VariableDeclaration' && node.type !== 'VariableDeclarator' && node.type !== 'FunctionDeclaration') exported = false
    const named = (name) => exported && node.id?.type === 'Identifier' && node.id.name === name
    // documentHead is an object: only its own htmlAttributes key counts.
    if (node.type === 'VariableDeclarator' && named('documentHead'))
      for (const property of literal(node.init)?.properties ?? []) if (keyName(property) === 'htmlAttributes') check(property.value)
    if ((node.type === 'VariableDeclarator' || node.type === 'FunctionDeclaration') && named('head')) head = true
    if (head && node.type === 'Property' && keyName(node) === 'htmlAttributes') check(node.value)
    for (const key in node) if (key !== 'parent') walk(node[key], exported, head)
  }
  walk(program, false, false)
  return offsets
}

// foreignFacts lists what tifa check needs to tell code written for another framework: the module
// names an app imports, its directives, the names it exports with the kind of value, and the calls
// of imported functions, and the <title> and <meta> elements of JSX. Each comes with its line and column. A file that does not parse has none:
// the build reports its syntax error.
function foreignFacts(program, code) {
  const facts = { imports: [], directives: [], exports: [], calls: [], tags: [] }
  const place = (offset) => {
    const before = code.slice(0, offset)
    return { line: before.split('\n').length, column: offset - before.lastIndexOf('\n') }
  }
  const bound = new Map()
  const unwrap = (node) => {
    while (node && ['TSAsExpression', 'TSSatisfiesExpression', 'TSNonNullExpression', 'ParenthesizedExpression'].includes(node.type)) node = node.expression
    return node
  }
  // kind says what an exported value is, for the names that other frameworks and Tifa both could use.
  const kind = (node) => {
    node = unwrap(node)
    switch (node?.type) {
      case 'FunctionDeclaration':
      case 'FunctionExpression':
      case 'ArrowFunctionExpression':
        return { kind: 'function' }
      case 'ObjectExpression':
        return { kind: 'object' }
      case 'Literal':
        return { kind: typeof node.value, value: String(node.value) }
      default:
        return { kind: 'other' }
    }
  }
  const source = (node) => (node?.source && typeof node.source.value === 'string' ? node.source : undefined)
  // inSvg counts the <svg> elements around the node: a <title> there is the tooltip of a graphic.
  // An element of HTML inside <foreignObject> is outside the graphic again.
  let inSvg = 0
  const jsxName = (element) => {
    const name = element.openingElement.name
    return name.type === 'JSXIdentifier' ? name.name : ''
  }
  const walk = (node) => {
    if (Array.isArray(node)) return node.forEach(walk)
    if (node === null || typeof node !== 'object') return
    if (node.type === 'JSXElement') {
      const name = jsxName(node)
      const isTag = (name === 'title' && inSvg === 0) || (name === 'meta' && !node.openingElement.attributes.some((a) => a.type === 'JSXAttribute' && a.name.name === 'itemProp'))
      if (isTag) facts.tags.push({ name, ...place(node.start) })
      const depth = name === 'svg' ? 1 : name === 'foreignObject' ? -inSvg : 0
      inSvg += depth
      for (const key in node) if (key !== 'parent') walk(node[key])
      inSvg -= depth
      return
    }
    switch (node.type) {
      case 'ImportDeclaration':
        for (const s of node.specifiers) bound.set(s.local.name, node.source.value)
      // falls through
      case 'ExportAllDeclaration':
      case 'ExportNamedDeclaration':
      case 'ImportExpression':
        if (source(node)) facts.imports.push({ spec: source(node).value, ...place(node.start) })
        break
      case 'ExpressionStatement':
        if (typeof node.directive === 'string') facts.directives.push({ value: node.directive, ...place(node.start) })
        break
      case 'CallExpression':
        if (node.callee.type === 'Identifier') facts.calls.push({ name: node.callee.name, ...place(node.start) })
        break
    }
    for (const key in node) if (key !== 'parent') walk(node[key])
  }
  walk(program)
  for (const call of facts.calls) call.from = bound.get(call.name) ?? ''
  for (const statement of program.body) {
    if (statement.type !== 'ExportNamedDeclaration' || statement.exportKind === 'type' || source(statement)) continue
    const d = statement.declaration
    if (d) {
      if (d.type === 'VariableDeclaration') {
        for (const v of d.declarations) if (v.id.type === 'Identifier') facts.exports.push({ name: v.id.name, ...kind(v.init), ...place(v.id.start) })
      } else if (d.type === 'FunctionDeclaration' && d.id) facts.exports.push({ name: d.id.name, kind: 'function', ...place(d.id.start) })
      continue
    }
    for (const s of statement.specifiers) {
      if (s.exportKind === 'type') continue
      const name = s.exported.type === 'Identifier' ? s.exported.name : s.exported.value
      facts.exports.push({ name, kind: 'other', ...place(s.exported.start) })
    }
  }
  return facts
}

const ops = {
  async exports({ files }) {
    const exports = {}
    for (const file of files) {
      const code = fs.readFileSync(file, 'utf8')
      const lang = path.extname(file).slice(1)
      const result = vite.parseSync(file, code, { lang, sourceType: 'module' })
      if (result.errors.length > 0) {
        throw new Error(result.errors.map((e) => e.codeframe || e.message).join('\n'))
      }
      const names = new Set()
      for (const statement of result.module.staticExports) {
        for (const entry of statement.entries) {
          if (entry.isType) continue
          if (entry.exportName.kind === 'Default') names.add('default')
          else if (entry.exportName.kind === 'Name') names.add(entry.exportName.name)
        }
      }
      exports[file] = [...names].sort()
    }
    return { exports }
  },

  async foreign({ files }) {
    const found = {}
    for (const file of files) {
      const code = fs.readFileSync(file, 'utf8')
      const result = vite.parseSync(file, code, { lang: path.extname(file).slice(1), sourceType: 'module' })
      if (result.errors.length === 0) found[file] = foreignFacts(result.program, code)
    }
    return { found }
  },

  async htmlLang({ files }) {
    const found = {}
    for (const file of files) {
      const code = fs.readFileSync(file, 'utf8')
      const result = vite.parseSync(file, code, { lang: path.extname(file).slice(1), sourceType: 'module' })
      if (result.errors.length > 0) {
        throw new Error(result.errors.map((e) => e.codeframe || e.message).join('\n'))
      }
      found[file] = langKeys(result.program).map((offset) => {
        const before = code.slice(0, offset)
        return { line: before.split('\n').length, column: offset - before.lastIndexOf('\n') }
      })
    }
    return { found }
  },

  async client() {
    const modules = new Set()
    const incomplete = await (await records())('client', modules, async (inputs) => {
      const builder = await createBuilder({ plugins: [inputs] })
      await builder.build(builder.environments.client)
    })
    return { modules: [...modules].sort(), incomplete }
  },

  async ssr({ assets, minify }) {
    if (process.env.NODE_ENV === 'production') {
      const built = await buildSSR(createBuilder, await records(), { assets, minify })
      return { ...built, warnings: takeWarnings() }
    }
    ssrWorker ??= startSSRWorker()
    takeWarnings() // what the dev server of this thread collected is not part of the bundle
    for (;;) {
      await restartsDone()
      const begun = restarts.begun
      try {
        const worker = ssrWorker
        // The SSR build leaves out the CSS of plain stylesheets (see plainStylesheet in the tifa
        // plugin), so their errors fail it no more. The dev server compiles the stylesheets the
        // pages link meanwhile, as the browser gets them, and an error fails the build. Those of the
        // last build are checked while this one runs, and the ones it adds after it.
        const linked = checkedStyles
        const checking = checkStyles(linked)
        // A thread that ended, such as by an error a plugin did not catch, would fail every later
        // build with that error, so a failed build gets a new thread too.
        const { styles, plainStyles, modules, incomplete, warnings } = await worker.build({ assets, minify }).finally(() => replaceSSRWorker(worker))
        const failed = (await checking) ?? (await checkStyles(styles.filter((file) => !linked.includes(file))))
        if (failed) throw failed
        checkedStyles = styles
        return { styles: styleLinks(styles), stylesheets: styles, plainStyles, modules, incomplete, warnings }
      } catch (err) {
        // A restart came in between: build again once it is done.
        if (restarts.begun === begun && !restarts.running) throw err
      }
    }
  },

  async ssrGraph({ changed }) {
    if (!server) throw new Error("the server render is prepared by Vite's dev server, which is not running")
    await packagesChanged()
    return afterRestarts(() => ssrGraph(changed ?? []))
  },

  async serve({ pollFiles: poll, runner: ssrRunner }) {
    // The tifa plugin reads it as it loads the config, also when Vite restarts the dev server.
    devState.ssrRunner = !!ssrRunner
    const earlier = new Set([...process.stdin.listeners('end'), ...process.listeners('SIGTERM')])
    // Port 0: the system gives a free port as the server listens, so no other program can take it
    // between the choice and the listen.
    const counted = await trackWatchers()
    server = await vite.createServer({ root, customLogger: logger, server: { host: '127.0.0.1', port: 0, strictPort: true } })
    checkPlugin(server.config)
    if (!counted && server.watcher._nodeFsHandler) {
      logger.warn("Vite's file watcher is not the one tifa knows, so a file edited right after Vite's dev server restarts may not be noticed until it changes again")
    }
    // Vite's dev server ends the process when stdin ends, as for a parent that went away, with
    // the listener it also adds for SIGTERM. Here stdin carries the requests, and its end starts
    // the close below, which first lets the SSR worker and the output finish. The stdin
    // listeners of plugins stay. A restart keeps the listener off: Vite adds it again only once
    // every server it created is closed.
    const sigterm = process.listeners('SIGTERM')
    for (const listener of process.stdin.listeners('end')) {
      if (!earlier.has(listener) && sigterm.includes(listener)) process.stdin.off('end', listener)
    }
    await server.listen()
    // Each restart creates its server from the inline config, Vite's after a change to its config
    // too, and listens on the port the config names: the one this server got, so the address
    // tifa dev sends the browser's module requests to stays. Left at 0, Vite 8.0 takes another.
    const { port } = server.httpServer.address()
    server.config.inlineConfig.server.port = port
    listening = true
    if ((poll && !watcherUsesFSEvents()) || devState.pollFiles) await pollFiles()
    if (ssrRunner) runner ??= await runnerEndpoint()
    packages.stamp ??= packagesStamp()
    // The plugins add the tags a page needs to the head of an empty document, as they would for
    // an index.html: Vite's client, and the React refresh runtime with @vitejs/plugin-react.
    // tifa build has no index.html and never runs transformIndexHtml, so any other tag would be
    // in the page of tifa dev and missing from production. Those are left out and warned of.
    const html = await server.transformIndexHtml('/', '<html><head></head><body></body></html>')
    const head = html.slice(html.indexOf('<head>') + 6, html.indexOf('</head>'))
    const kept = []
    for (const [tag] of head.matchAll(/<(script|style|noscript)\b[^>]*>[\s\S]*?<\/\1>|<!--[\s\S]*?-->|<[^>]+>/g)) {
      if (/^<script\b[^>]*\bsrc="[^"]*\/@vite\/client"/.test(tag) || tag.includes('/@react-refresh"')) kept.push(tag)
      else if (!tag.startsWith('<!--')) {
        logger.warn(`A plugin adds ${tag} to the head with transformIndexHtml. tifa dev leaves it out, and tifa build never has it, so production does not either`)
      }
    }
    return { port, head: kept.join('\n'), ...(runner ? { runner: { addr: runner.addr, token: runner.token } } : {}) }
  },

  async content({ alone, command, partial }) {
    if (alone) {
      // An app without pages: no bundle and no dev server, only the config with its plugins.
      const config = await vite.resolveConfig({ root, logLevel: 'warn', customLogger: logger }, 'build')
      const plugin = config.plugins.find((p) => p.name === 'tifa:markdown')
      if (!config.configFile || !plugin) {
        const file = config.configFile ? path.relative(root, config.configFile) : 'vite.config.ts'
        throw new Error(
          `the app has content collections, and tifa turns their Markdown into HTML with the tifa plugin of Vite, which ${file} does not use: add it\n\n` +
            "\timport tifa from './.tifa/vite.js'\n\texport default { plugins: [tifa()] }",
        )
      }
      for (const warning of await plugin.api.convert({ alone, command, partial })) logger.warn(warning)
      return {}
    }
    if (!server) throw new Error("the content is converted by Vite's dev server, which is not running")
    await restartsDone()
    const plugin = server.config.plugins.find((p) => p.name === 'tifa:markdown')
    if (!plugin) throw new Error('vite.config.ts does not use the tifa plugin, which converts the content')
    for (const warning of await plugin.api.convert({ partial })) logger.warn(warning)
    return {}
  },

  async styles({ files }) {
    if (!server) throw new Error("the stylesheets are checked by Vite's dev server, which is not running")
    await restartsDone()
    const failed = await checkStyles(files)
    if (failed) throw failed
    return {}
  },

  async pollFiles() {
    if (!watcherUsesFSEvents()) await pollFiles()
    return { polling: watcherPolls(), fsEvents: watcherUsesFSEvents(), counted: !!server && scans.has(server.watcher) }
  },

  async script({ dir, file, plugin, format }) {
    const { localesPlugin, ssrEnvironment, ssrPlugin } = await import(pathToFileURL(plugin).href)
    const env = ssrEnvironment(path.resolve(dir, file), path.join(dir, 'out'))
    if (format) env.build.rolldownOptions.output.format = format
    const builder = await vite.createBuilder({
      root: dir,
      configFile: false,
      logLevel: 'warn',
      customLogger: logger,
      plugins: [ssrPlugin(() => fs.realpathSync(dir), async () => vite), localesPlugin(() => fs.realpathSync(dir))],
      environments: {
        ssr: {
          ...env,
          // The host patches change the CommonJS files of abort-controller and event-target-shim,
          // which their package.json names without an extension, so .js comes before .mjs.
          resolve: { ...env.resolve, extensions: ['.js', '.mjs', '.mts', '.ts', '.jsx', '.tsx', '.json'] },
          build: { ...env.build, minify: true, write: false },
        },
      },
    })
    const result = await builder.build(builder.environments.ssr)
    const [chunk] = (Array.isArray(result) ? result[0] : result).output
    return { code: chunk.code, modules: Object.keys(chunk.modules) }
  },
}

// addInput adds the file of the module ID id to modules, unless it is a virtual module or in
// node_modules.
function addInput(modules, id) {
  if (typeof id !== 'string' || id.startsWith('\0')) return
  const file = id.split('?')[0]
  if (!file.split(/[\\/]/).includes('node_modules')) modules.add(file)
}

// watchedBuilds returns record(env, modules, build) for the builds of one thread with the Vite at
// the URL vite. It runs build(plugin), which builds the environment named env with plugin added,
// and adds to modules the files the build read outside node_modules (see addInput), which tifa
// records so that tifatest can tell a front end older than its sources. It returns why those are
// not all of them, or '' when they are.
//
// The files are the modules of the build, and the watch files of the Rolldown bundles closed
// while it runs: the files of the modules Rolldown read from disk and every file a plugin added
// with this.addWatchFile, from any plugin and any context, already resolved against Rolldown's
// cwd, and the files the Vite config imports, which Vite bundles with Rolldown too. Rolldown gives
// them only on its bundle object, in the getter watchFiles, which it marks experimental and
// hidden and which Vite reads for its worker bundles. Vite's build creates the bundle with
// rolldown() and closes it without handing it out, so watchedBuilds wraps close once on the
// prototype of the bundles of the rolldown that Vite imports. The list is not complete when that
// Rolldown cannot be loaded, has no watchFiles or fails to read them, or closes no bundle there
// once the build of env started. A module whose ID is not an absolute path, such as an external one like node:fs or a
// virtual one, has no file. The SSR worker thread runs its source text, so it uses only its
// argument and addInput.
async function watchedBuilds(vite) {
  let version = 'of Vite'
  let bundle = null // the prototype of the bundles
  let unloaded = ''
  try {
    const { createRequire } = await import('node:module')
    const { pathToFileURL } = await import('node:url')
    const { rolldown, VERSION } = await import(pathToFileURL(createRequire(vite).resolve('rolldown')).href)
    version = VERSION
    const probe = await rolldown({ input: [] })
    bundle = Object.getPrototypeOf(probe)
    await probe.close()
  } catch (err) {
    unloaded = `the Rolldown of Vite cannot be loaded: ${err instanceof Error ? err.message : err}`
  }
  let modules = null // of the build that runs
  let building = false // the build of env started
  let closed = 0 // the bundles closed since
  let missing = '' // why a bundle gave no watch files
  if (bundle) {
    const close = bundle.close
    bundle.close = async function () {
      try {
        if (modules && !this.closed) {
          const into = modules
          if (building) closed++
          try {
            const files = await this.watchFiles
            if (Array.isArray(files)) for (const file of files) addInput(into, file)
            else missing = 'has no watchFiles on its bundles'
          } catch (err) {
            missing = `cannot read the watchFiles of a bundle: ${err instanceof Error ? err.message : err}`
          }
        }
      } finally {
        await close.call(this)
      }
    }
  }
  return async (env, into, build) => {
    if (modules) throw new Error('two builds ran at once on one thread')
    modules = into
    building = false
    closed = 0
    missing = ''
    const plugin = {
      name: 'tifa:inputs',
      applyToEnvironment: (environment) => environment.name === env,
      buildStart() {
        building = true
      },
      async generateBundle() {
        const { isAbsolute } = await import('node:path')
        for (const id of this.getModuleIds()) {
          if (isAbsolute(id)) addInput(into, id)
        }
      },
    }
    try {
      await build(plugin)
    } finally {
      modules = null
    }
    if (unloaded) return unloaded
    if (missing) return `Rolldown ${version} ${missing}`
    if (closed === 0) return `Vite's build closed no bundle of Rolldown ${version}`
    return ''
  }
}

// buildSSR builds the SSR bundle with the builder that createBuilder returns, with plugins added
// to those of the Vite config, and returns modules, the files the build read outside node_modules,
// and incomplete, why those are not all of them (see watchedBuilds, whose record is record). The
// SSR worker thread runs its source text, so it uses only its arguments, watchedBuilds and
// addInput.
async function buildSSR(createBuilder, record, { assets, minify }, plugins = [], define = {}) {
  const modules = new Set()
  const incomplete = await record('ssr', modules, async (inputs) => {
    const builder = await createBuilder({
      plugins: [...plugins, inputs],
      environments: {
        ssr: { define: { __TIFA_ASSETS__: JSON.stringify(assets), ...define }, build: { minify } },
      },
    })
    await builder.build(builder.environments.ssr)
  })
  return { modules: [...modules].sort(), incomplete }
}

// ssrThread runs on the SSR worker thread, next to buildSSR. Vite reads NODE_ENV once per
// thread, so the worker loads its own copy of Vite with NODE_ENV set to production and runs
// buildSSR for each message.
//
// The worker builds for tifa dev, where the browser gets its modules from Vite's dev server. An
// asset a module imports by URL, such as an image, then gets its URL from the dev server too: the
// worker asks the main thread to load it in the dev server's client environment, so the server
// render and the browser modules use one URL. Each build also answers with the stylesheets the
// bundle imports, in the order the modules run, for the head of dev pages.
async function ssrThread() {
  const { parentPort, workerData } = await import('node:worker_threads')
  const vite = await import(workerData.vite)
  const logger = vite.createLogger('warn', { allowClearScreen: false })
  const logError = logger.error
  logger.error = (msg, options) => {
    if (!/Build failed in /.test(msg)) logError(msg, options)
  }
  const createBuilder = (inline) =>
    vite.createBuilder({ root: workerData.root, logLevel: 'warn', customLogger: logger, ...inline })
  let watched = null
  const record = () => (watched ??= watchedBuilds(workerData.vite))
  // The worker builds with NODE_ENV production, which gives React its production build and Vite the
  // env of a build. The browser modules of tifa dev get the env of Vite's dev server, and a page that
  // reads it renders other text on the server than in the browser, so the bundle gets the same values,
  // BASE_URL among them, which the tifa plugin sets to '/' for the dev server, as a build has it.
  const devEnv = { 'import.meta.env.MODE': '"development"', 'import.meta.env.DEV': 'true', 'import.meta.env.PROD': 'false', 'import.meta.env.BASE_URL': '"/"' }
  const loads = new Map() // the loads the main thread has not answered, by ref
  let nextLoad = 0
  const devAssets = {
    name: 'tifa:dev-assets',
    enforce: 'pre',
    applyToEnvironment: (env) => env.name === 'ssr',
    load(id) {
      // ?raw and ?inline give the content, which is the same in both.
      if (id.startsWith('\0') || /[?&](?:raw|inline)(?:&|=|$)/.test(id)) return null
      if (!/[?&]url(?:&|=|$)/.test(id) && !this.environment.config.assetsInclude(id.split('?')[0])) return null
      const ref = ++nextLoad
      return new Promise((resolve, reject) => {
        loads.set(ref, { resolve, reject })
        parentPort.postMessage({ load: id, ref })
      })
    },
  }
  // devStyles collects the stylesheets of a build into found.styles, and sets found.plain when the
  // build takes every stylesheet for its side effect alone: a file imported with no query, not a CSS
  // module, that exports nothing. No text of a stylesheet then reaches the bundle, and an edit of a
  // plain one leaves it as it is. Any other stylesheet, such as one imported with ?inline or a CSS
  // module, may take in the text of the stylesheets it imports, so then no edit does.
  const devStyles = (found) => ({
    name: 'tifa:dev-styles',
    applyToEnvironment: (env) => env.name === 'ssr',
    generateBundle(_, bundle) {
      const style = /\.(?:css|less|sass|scss|styl|stylus|pcss|postcss|sss)(?:$|\?)/
      found.plain = true
      for (const id of this.getModuleIds()) {
        if (!style.test(id)) continue
        const exports = this.getModuleInfo(id)?.exports
        if (id.startsWith('\0') || id.includes('?') || /\.module\.[^/\\]*$/.test(id) || !Array.isArray(exports) || exports.length > 0) found.plain = false
      }
      const entry = Object.values(bundle).find((output) => output.type === 'chunk' && output.isEntry)
      const seen = new Set()
      const visit = (id) => {
        if (seen.has(id)) return
        seen.add(id)
        if (/\.(?:css|less|sass|scss|styl|stylus|pcss|postcss|sss)$/.test(id)) found.styles.push(id)
        const info = this.getModuleInfo(id)
        for (const dep of [...(info?.importedIds ?? []), ...(info?.dynamicallyImportedIds ?? [])]) visit(dep)
      }
      visit(entry.facadeModuleId)
    },
  })
  parentPort.on('message', async ({ id, request, ref, code, error, close }) => {
    // With its port closed the thread has nothing left to do and ends on its own, after its
    // output, which an end by terminate() may drop.
    if (close) return parentPort.close()
    if (ref !== undefined) {
      const load = loads.get(ref)
      loads.delete(ref)
      if (error === undefined) load.resolve(code)
      else load.reject(new Error(error))
      return
    }
    try {
      const found = { styles: [], plain: false }
      takeWarnings()
      const { modules, incomplete } = await buildSSR(createBuilder, await record(), request, [devAssets, devStyles(found)], devEnv)
      parentPort.postMessage({ id, styles: found.styles, plainStyles: found.plain, modules, incomplete, warnings: takeWarnings() })
    } catch (err) {
      let text = err instanceof Error ? err.message : String(err)
      if (err?.frame && !text.includes(err.frame)) text += '\n' + err.frame
      parentPort.postMessage({ id, error: text })
    }
  })
}

// Every SSR build runs in a new worker thread, and replaceSSRWorker ends the thread afterwards.
// Every build creates a Vite builder, and a thread never frees all of one: Vite loads the bundled
// Vite config as a new ES module three times per builder (once for the config and once per
// environment), which Node never unloads, and Rolldown's native callbacks keep the plugins and
// environments of each build (rolldown/rolldown#10887, fixed in 1.2.16, and #11444, fixed after
// 1.3.2). Garbage also piles up in the heap of a thread that builds again and again: on the example
// shop 20 builds in one thread (the old limit was 10 per thread) peaked at 2.6 GB for the Node
// process, and a new thread per build peaks at 1.7 GB (with MIMALLOC_PURGE_DELAY=0, see node.go).
// Ending the thread frees all of it. The new thread loads Vite while tifa dev waits for the next
// edit, so a build does not wait for it.
// replaceSSRWorker starts a new SSR worker for the next builds and closes old.
function replaceSSRWorker(old) {
  ssrWorker = startSSRWorker()
  const closed = old.close(closeTimeout).finally(() => retiring.delete(closed))
  retiring.add(closed)
}

// startSSRWorker starts the SSR worker thread. Its build returns once the worker has built the
// bundle, and throws the error of a failed build. Its close returns once the worker has ended and all it printed is in the
// output of this process. Given a timeout in milliseconds, close stops a worker that has not
// ended by then, which may drop the end of what it printed.
function startSSRWorker() {
  const worker = new Worker(`${addInput}\n${takeWarnings}\n${watchedBuilds}\n${buildSSR}\n(${ssrThread})()`, {
    eval: true,
    env: { ...process.env, NODE_ENV: 'production' },
    workerData: { vite: import.meta.resolve('vite'), root },
    stdout: true,
    stderr: true,
  })
  worker.stdout.pipe(process.stdout, { end: false })
  worker.stderr.pipe(process.stderr, { end: false })
  // The streams end once the worker has ended on its own and all it printed came through.
  const printed = Promise.all([worker.stdout, worker.stderr].map((stream) => new Promise((resolve) => stream.once('end', resolve))))
  const exited = new Promise((resolve) => worker.once('exit', resolve))
  const pending = new Map()
  let next = 0
  let failed = null
  const fail = (err) => {
    failed = err
    for (const { reject } of pending.values()) reject(err)
    pending.clear()
  }
  worker.on('message', ({ id, error, load, ref, ...result }) => {
    if (load !== undefined) {
      devLoad(load).then(
        (code) => worker.postMessage({ ref, code }),
        (err) => worker.postMessage({ ref, error: message(err) }),
      )
      return
    }
    const call = pending.get(id)
    pending.delete(id)
    if (error === undefined) call.resolve(result)
    else call.reject(new Error(error))
  })
  worker.on('error', fail)
  worker.on('exit', (code) => fail(new Error(`the SSR worker thread exited with code ${code}`)))
  worker.unref()
  return {
    build(request) {
      if (failed) return Promise.reject(failed)
      const id = ++next
      return new Promise((resolve, reject) => {
        pending.set(id, { resolve, reject })
        worker.postMessage({ id, request })
      })
    },
    async close(timeout) {
      // An unreferenced worker would let this process end before the worker does.
      worker.ref()
      worker.postMessage({ close: true })
      // A plugin may keep the worker alive. Without a timeout, the close timeout of the driver
      // then ends the process.
      if (timeout === undefined) {
        await exited
        await printed
        return
      }
      const timer = setTimeout(() => worker.terminate(), timeout)
      await exited
      clearTimeout(timer)
      // The streams of a stopped worker may not end.
      await Promise.race([printed, new Promise((resolve) => setTimeout(resolve, timeout).unref())])
    },
  }
}

// afterRestarts runs work on the dev server once no restart runs, and again when one came in
// between and made it fail.
async function afterRestarts(work) {
  for (;;) {
    await restartsDone()
    const begun = restarts.begun
    try {
      return await work()
    } catch (err) {
      if (restarts.begun === begun && !restarts.running) throw err
    }
  }
}

// serverEntry is the entry of the server render, as the dev server names it.
const serverEntry = '/.tifa/server.ts'

// epoch names the module instances a dev VM may keep: the dev server it imported them from (a
// restart may bring another config and plugins) and the run of the dependency optimizer of the ssr
// environment whose files they import. An optimizer run that changes the files of the dependencies
// gives them a new browserHash, and Vite drops every module of the environment then. A VM of another
// epoch is thrown away, never patched: two runs would give it two copies of React or i18next.
function epoch() {
  return `${restarts.begun}:${server.environments.ssr.depsOptimizer?.metadata.browserHash ?? ''}`
}

// optimizerTimeout is how long ssrGraph waits for the dependency optimizer of the ssr environment.
const optimizerTimeout = 120_000

// optimizerIdle returns once the dependency optimizer of env has no work: its scan has ended and
// every dependency it discovered is optimized, with the request it may wait for finished.
async function optimizerIdle(env) {
  const optimizer = env.depsOptimizer
  if (!optimizer) return
  // tifa dev reads what the optimizer does from these fields, which are not public: a Vite that
  // changed them fails here rather than letting a VM import half the modules of a run.
  const { metadata } = optimizer
  if (typeof metadata?.browserHash !== 'string' || typeof metadata.discovered !== 'object') {
    throw new Error("tifa dev does not know the dependency optimizer of this Vite: run tifa dev --ssr=bundle, and tell Tifa's maintainers which Vite this is")
  }
  const deadline = Date.now() + optimizerTimeout
  for (;;) {
    if (Date.now() > deadline) throw new Error(`Vite's dependency optimizer of the server render did not finish in ${optimizerTimeout / 1000} s`)
    await env.waitForRequestsIdle()
    if (optimizer.scanProcessing) {
      await optimizer.scanProcessing
      continue
    }
    const pending = Object.values(optimizer.metadata.discovered)
      .map((dep) => dep.processing)
      .filter(Boolean)
    if (pending.length === 0) return
    await Promise.all(pending)
  }
}

// transformed holds the transform of each module of the ssr environment that an ssrGraph answered
// with, by module id: the last one that reached the module. A module whose transform is another one
// now changed since, whoever dropped it: tifa, Vite's watcher, a change of tsconfig.json or the
// dependency optimizer. A module stays after it leaves the graph, since the dev VMs keep what they
// imported: one that comes back changed is named then.
const transformed = new Map()

// ssrGraph brings the ssr environment of the dev server up to date after the files changed (relative
// to the root) changed. The dev server's watcher may not have seen an edit yet, so the modules of those
// files go first. Then it transforms every module the server render reaches
// from serverEntry, through static and dynamic imports and the files plugins added, as the SSR build
// did: an error of a module fails here, before any VM imports it. The dependencies the optimizer
// finds meanwhile are optimized before it returns. When that run changed the files of the
// dependencies, which drops every module (see epoch), it transforms them all again, so the VMs import
// one run only.
//
// It answers with ids, the modules whose code changed since the last call, which the dev VMs drop
// with their importers, epoch,
// the styles the head links (the stylesheets the modules import, in the order they run), stylesheets,
// their files, plainStyles, whether every stylesheet is imported for its side effect alone (see
// plainStylesheet in the tifa plugin), modules, the files outside node_modules it read, and the
// warnings of the tifa plugin for them.
async function ssrGraph(changed) {
  const env = server.environments.ssr
  // changed holds paths relative to the root, and the dev server may know a file by its real path.
  const files = new Set(changed.flatMap((rel) => [path.join(root, rel), path.join(realRoot, rel)]))
  for (const file of files) {
    for (const mod of env.moduleGraph.getModulesByFile(vite.normalizePath(file)) ?? []) env.moduleGraph.invalidateModule(mod)
  }
  for (let rounds = 1; ; rounds++) {
    const before = epoch()
    const graph = await crawl(env)
    await optimizerIdle(env)
    if (epoch() === before) {
      const failed = await checkStyles(graph.stylesheets)
      if (failed) throw failed
      const plugin = server.config.plugins.find((p) => p.name === 'tifa:ssr')
      const warnings = plugin?.api?.devWarnings([...graph.ids]) ?? []
      const modules = new Set(graph.modules)
      const watching = server.config.plugins.find((p) => p.name === 'tifa:dev-watch-files')
      // A plugin may watch a pattern, such as Tailwind's *, which names no file to list.
      for (const file of watching.api.devWatchFiles()) if (path.isAbsolute(file)) addInput(modules, file)
      const loads = await importsAtRunTime(env, graph.ids)
      if (loads.length > 0) {
        warnings.push(
          'the server modules may load modules at run time, which the SSR bundle of tifa build cannot do: once the app ' +
            'is built, a server render that reaches one of these places fails. The list is a hint, it may name code no ' +
            `render reaches:\n${loads.join('\n')}`,
        )
      }
      const ids = []
      for (const id of graph.ids) {
        const result = env.moduleGraph.getModuleById(id)?.transformResult
        if (transformed.has(id) && transformed.get(id) !== result) ids.push(id)
        transformed.set(id, result)
      }
      return { ...graph, ids, modules: [...modules].sort(), epoch: epoch(), styles: styleLinks(graph.stylesheets), warnings }
    }
    if (rounds === 5) throw new Error("Vite's dependency optimizer of the server render kept changing the dependencies")
  }
}

// packageFiles are the files a package manager writes when it installs, adds, removes or upgrades
// packages: the manifest, the lockfiles, and the records it keeps in node_modules, among them those
// Vite hashes to tell whether the dependencies it optimized are those installed. Vite reads them only
// as a dev server starts, and the module runner imports the packages from what the optimizer of the
// ssr environment made of them, so another version installed while tifa dev runs would never reach
// the server render.
const packageFiles = [
  'package.json', 'pnpm-lock.yaml', 'package-lock.json', 'yarn.lock', 'bun.lock', 'bun.lockb',
  'node_modules/.modules.yaml', 'node_modules/.pnpm/lock.yaml', 'node_modules/.package-lock.json',
  'node_modules/.yarn-state.yml', 'node_modules/.yarn-integrity',
]

// packages holds the stamp of packageFiles the dev server's optimizers ran with.
const packages = { stamp: null }

// packagesStamp returns the size and time of change of each of packageFiles in the root and the
// folders above it, where the lockfile of a workspace is.
function packagesStamp() {
  const stamps = []
  for (let dir = realRoot; ; dir = path.dirname(dir)) {
    for (const name of packageFiles) {
      try {
        const info = fs.statSync(path.join(dir, name))
        stamps.push(`${dir}/${name}:${info.size}:${info.mtimeMs}`)
      } catch {}
    }
    if (path.dirname(dir) === dir) return stamps.join('\n')
  }
}

// packagesChanged restarts the dev server with its dependency optimizers forced to run again when
// packageFiles changed since they last ran: the dev VMs then import the packages as installed, and
// the new epoch replaces every VM. The browser gets them too.
async function packagesChanged() {
  const stamp = packagesStamp()
  if (packages.stamp === null || stamp === packages.stamp) return
  await restartsDone()
  packages.stamp = stamp
  await server.restart(true)
}

// importsAtRunTime lists the modules of ids outside node_modules that import a module whose name is
// known only at run time, such as import(name), relative to the root. The module runner loads it,
// the SSR bundle of tifa build cannot (see hostLoads in the tifa plugin), so tifa dev warns of it
// as the build of the SSR bundle does.
async function importsAtRunTime(env, ids) {
  const { ssrDynamicImportKey } = await import('vite/module-runner')
  const call = new RegExp(`${ssrDynamicImportKey}\\(\\s*(?!(?:'[^'\\n]*'|"[^"\\n]*"|\`[^\`$]*\`)\\s*[,)])`)
  const found = []
  for (const id of ids) {
    if (id.includes('/node_modules/') || id.startsWith('\0')) continue
    const code = env.moduleGraph.getModuleById(id)?.transformResult?.code ?? ''
    if (call.test(code)) found.push(vite.normalizePath(path.relative(realRoot, id.split('?')[0])))
  }
  return found.sort()
}

// crawl transforms the modules the server render reaches in env, and returns their ids, the files
// outside node_modules they read, the stylesheets in the order the modules run and whether all of
// those are plain. The modules of the dependency optimizer are bundles of node_modules: it stops
// there.
async function crawl(env) {
  const optimizer = env.depsOptimizer
  const done = new Map() // url -> {mod, deps}
  const transform = async (url) => {
    if (done.has(url)) return
    done.set(url, null)
    const result = await env.transformRequest(url)
    const mod = await env.moduleGraph.getModuleByUrl(url)
    // What the code imports, static imports first in their order, then the dynamic imports of a
    // name in the code: what the module runner fetches. The other imported modules of the graph
    // are files a plugin watches (addWatchFile), which are read but not imported.
    const deps = []
    for (const written of [...(result?.deps ?? []), ...(result?.dynamicDeps ?? [])]) {
      // A virtual module is written /@id/ with __x00__ for its NUL, as Vite's unwrapId reads it.
      const dep = written.startsWith('/@id/') ? written.slice('/@id/'.length).replace('__x00__', '\0') : written
      const imported = await env.moduleGraph.getModuleByUrl(dep)
      if (optimizer?.isOptimizedDepFile(imported?.id ?? imported?.file ?? dep)) continue
      deps.push(dep)
    }
    done.set(url, { mod, deps })
    await Promise.all(deps.map(transform))
  }
  await transform(serverEntry)
  const ids = new Set()
  const modules = new Set()
  const stylesheets = []
  let plain = true
  const style = /\.(?:css|less|sass|scss|styl|stylus|pcss|postcss|sss)(?:$|\?)/
  const visited = new Set()
  const visit = (url) => {
    const { mod, deps } = done.get(url) ?? {}
    if (!mod || visited.has(mod)) return
    visited.add(mod)
    if (mod.id) {
      ids.add(mod.id)
      addInput(modules, mod.id)
    }
    if (mod.id && style.test(mod.id)) {
      const id = mod.id
      if (id.startsWith('\0') || id.includes('?') || /\.module\.[^/\\]*$/.test(id)) plain = false
      else stylesheets.push(mod.file)
    }
    for (const watched of mod.importedModules) addInput(modules, watched.file ?? watched.id)
    for (const dep of deps) visit(dep)
  }
  visit(serverEntry)
  return { ids, modules: [...modules].sort(), stylesheets, plainStyles: plain }
}

// mapMarker starts the comment with the source map that Vite ends the code of a module with, inline.
const mapMarker = '\n//# sourceMappingURL=data:application/json;'

// maps holds the source map of each module a fetchModule answered with, by module ID: the one of the
// last answer, with the number of that answer (rev). The answers carry the number and not the map:
// the map is megabytes of base64 that the VM never reads, so the app's Go side asks for it when it
// names a place of the module in the sources (GET /sourcemap).
const maps = new Map()
let mapRevs = 0

// moduleAnswer makes the answer of a fetchModule: json, the Buffer of {"result": ...} with the code
// cut off the source map that Vite ended it with, inline. id and rev name the map, which maps keeps,
// and rev is 0 for a module without one.
function moduleAnswer(result) {
  const code = result?.code
  const at = typeof code === 'string' ? code.lastIndexOf(mapMarker) : -1
  const base64 = at < 0 ? -1 : code.indexOf('base64,', at)
  const moduleId = typeof result?.id === 'string' ? result.id : null
  if (base64 < 0 || moduleId === null) return { json: Buffer.from(JSON.stringify({ result })), id: '', rev: 0, moduleId, external: result?.externalize !== undefined }
  const rev = ++mapRevs
  maps.set(moduleId, { rev, map: code.slice(base64 + 'base64,'.length).trim() })
  return { json: Buffer.from(JSON.stringify({ result: { ...result, code: code.slice(0, at) } })), id: moduleId, rev, moduleId, external: false }
}

// answered holds the answers to the fetchModule requests of the dev VMs, by the JSON of the
// request, and answeredEpoch the epoch they are from. A VM that loads takes them in one request
// (preloadFrame) in place of asking for each module, as the app restarts after an edit of Go code,
// when no module changed. Each answer keeps the transform of its module that it came from (ref), and
// it is given only while the module still has that one: a module that changed since, whoever
// dropped its transform (see transformed), is asked for again.
const answered = new Map()
let answeredEpoch = ''

// rememberAnswer keeps answer for the next VM. The requests a VM answers from its own modules
// (cached) are not kept.
function rememberAnswer(env, data, answer) {
  if (data[2]?.cached) return
  const current = epoch()
  if (answeredEpoch !== current) {
    answered.clear()
    answeredEpoch = current
  }
  let ref = null
  if (answer.moduleId !== null) {
    ref = env.moduleGraph.getModuleById(answer.moduleId)?.transformResult ?? null
    if (ref === null) return
  } else if (!answer.external) {
    return
  }
  answered.set(JSON.stringify(data), { ...answer, ref })
}

// preloadFrame returns what the VM that loads can take: the answers that still hold, as
// [4 bytes: length, then the bytes] of the request, the JSON, the module ID and the number of its
// source map, one entry after the other.
function preloadFrame(env) {
  const current = epoch()
  if (answeredEpoch !== current) {
    answered.clear()
    answeredEpoch = current
  }
  const parts = []
  const part = (value) => {
    const bytes = Buffer.from(value)
    const length = Buffer.alloc(4)
    length.writeUInt32BE(bytes.length)
    parts.push(length, bytes)
  }
  for (const [key, entry] of answered) {
    if (entry.ref !== null && env.moduleGraph.getModuleById(entry.moduleId)?.transformResult !== entry.ref) {
      answered.delete(key)
      continue
    }
    part(key)
    part(entry.json)
    part(entry.id)
    part(String(entry.rev))
  }
  return Buffer.concat(parts)
}

// runnerEndpoint starts the HTTP server the dev VMs of the app reach Vite's dev server through,
// on 127.0.0.1 and a free port, and returns its address, its token and close. A request without
// the token, which only tifa dev and its app have, gets 403. It outlives restarts of the dev server
// and waits for one that runs. Every answer carries the epoch the modules come from in X-Tifa-Epoch.
//
//	POST /invoke {name, data}   what the module runner asks the server: fetchModule with its
//	                            arguments, or getBuiltins. The answer is {result} or {error},
//	                            which the runner's transport hands on
//	GET /preload                the answers to the fetchModule requests that still hold, for a VM that
//	                            loads to take at once, see preloadFrame
//	GET /sourcemap?id=&rev=     the source map of a module in base64: the one an answer named with its
//	                            rev, 404 when the module was fetched again since
//	GET /boot                   {runner, runnerFile, root}: the source of the module runner of
//	                            the app's Vite (vite/module-runner), its path, and the root with
//	                            forward slashes, which the ids of modules start with
async function runnerEndpoint() {
  const token = crypto.randomBytes(32).toString('hex')
  const expected = Buffer.from(token)
  const authorized = (req) => {
    const given = Buffer.from(String(req.headers['x-tifa-token'] ?? ''))
    return given.length === expected.length && crypto.timingSafeEqual(given, expected)
  }
  const reply = (res, status, value) => {
    res.writeHead(status, { 'content-type': 'application/json', 'x-tifa-epoch': server ? epoch() : '' })
    res.end(JSON.stringify(value))
  }
  // replyModule sends the answer of a fetchModule, see moduleAnswer. The headers name the source map
  // of the module, which the app's Go side asks for (GET /sourcemap) when it names a place in it.
  const replyModule = (res, answer) => {
    const headers = { 'content-type': 'application/json', 'content-length': answer.json.length, 'x-tifa-epoch': epoch() }
    if (answer.rev !== 0) {
      headers['x-tifa-module-id'] = encodeURIComponent(answer.id)
      headers['x-tifa-map-rev'] = String(answer.rev)
    }
    res.writeHead(200, headers)
    res.end(answer.json)
  }
  const http_ = http.createServer(async (req, res) => {
    if (!authorized(req)) return reply(res, 403, { error: { message: 'tifa dev: wrong token' } })
    try {
      if (req.method === 'GET' && req.url === '/boot') {
        const file = fileURLToPath(import.meta.resolve('vite/module-runner'))
        return reply(res, 200, {
          runner: fs.readFileSync(file, 'utf8'),
          runnerFile: file,
          root: vite.normalizePath(root),
        })
      }
      if (req.method === 'GET' && req.url === '/preload') {
        const frame = await afterRestarts(async () => {
          if (!server) throw new Error("Vite's dev server is not running")
          return preloadFrame(server.environments.ssr)
        })
        res.writeHead(200, { 'content-type': 'application/octet-stream', 'content-length': frame.length, 'x-tifa-epoch': epoch() })
        return res.end(frame)
      }
      if (req.method === 'GET' && req.url.startsWith('/sourcemap?')) {
        const query = new URL(req.url, 'http://localhost').searchParams
        const kept = maps.get(query.get('id'))
        // A module fetched again since has another map: the one of the code the VM has is gone.
        if (kept?.rev !== Number(query.get('rev'))) return reply(res, 404, { error: { message: 'tifa dev: no such source map' } })
        res.writeHead(200, { 'content-type': 'text/plain', 'content-length': Buffer.byteLength(kept.map) })
        return res.end(kept.map)
      }
      if (req.method !== 'POST' || req.url !== '/invoke') return reply(res, 404, { error: { message: `tifa dev: no ${req.method} ${req.url}` } })
      let body = ''
      req.setEncoding('utf8')
      for await (const chunk of req) body += chunk
      const { name, data } = JSON.parse(body)
      const result = await afterRestarts(async () => {
        if (!server) throw new Error("Vite's dev server is not running")
        const env = server.environments.ssr
        switch (name) {
          case 'fetchModule': {
            const answer = moduleAnswer(await env.fetchModule(...data))
            rememberAnswer(env, data, answer)
            return answer
          }
          case 'getBuiltins':
            return env.config.resolve.builtins.map((b) => (typeof b === 'string' ? { type: 'string', value: b } : { type: 'RegExp', source: b.source, flags: b.flags }))
          default:
            throw new Error(`tifa dev: the module runner asked for ${name}, which tifa does not know`)
        }
      })
      if (name === 'fetchModule') return replyModule(res, result)
      reply(res, 200, { result })
    } catch (err) {
      reply(res, 200, { error: { name: err?.name ?? 'Error', message: message(err), stack: err?.stack } })
    }
  })
  await new Promise((resolve, reject) => {
    http_.once('error', reject)
    http_.listen(0, '127.0.0.1', resolve)
  })
  http_.unref()
  const { address, port } = http_.address()
  return { addr: `${address}:${port}`, token, close: () => http_.close() }
}

// changedOutside writes a notice for an event of the dev server's watcher about a file outside
// the root and outside node_modules: the dev server watches what it loads from there, such as a
// package of the workspace, and the SSR bundle may import it too.
function changedOutside(event, file) {
  if (!['add', 'change', 'unlink'].includes(event) || !outside(file)) return
  if (event === 'unlink') goneOutside.add(file)
  else goneOutside.delete(file)
  answer({ notice: 'changed', file })
}

// outside reports whether file is outside the root and outside node_modules.
function outside(file) {
  for (const r of [root, realRoot]) {
    const rel = path.relative(r, file)
    if (rel !== '..' && !rel.startsWith('..' + path.sep) && !path.isAbsolute(rel)) return false
  }
  return !file.split(/[\\/]/).includes('node_modules')
}

// watchFiles gives watcher files to watch and returns once it has read them. Given a file that
// does not exist, chokidar 3 watches its folder for it, and a file that appears while it reads
// the folder is never watched: chokidar takes it as there from the start and lists it nowhere, so
// no later edit of it has an event. Once the reading ends, a file that exists and is not watched
// is given again, as a file that exists.
async function watchFiles(watcher, files) {
  watcher.add(files)
  await scanned(watcher)
  const watched = new Set()
  for (const [dir, names] of Object.entries(watcher.getWatched())) {
    for (const name of names) watched.add(path.resolve(root, dir, name))
  }
  const missed = files.filter((file) => !watched.has(file) && fs.existsSync(file))
  if (missed.length === 0) return
  watcher.add(missed)
  await scanned(watcher)
}

// watchedOutside returns the files outside the root and outside node_modules that the dev
// server's watcher watches.
function watchedOutside() {
  const files = []
  for (const [dir, names] of Object.entries(server.watcher.getWatched())) {
    for (const name of names) {
      const file = path.resolve(root, dir, name)
      if (!outside(file)) continue
      try {
        if (fs.statSync(file).isFile()) files.push(file)
      } catch {} // gone meanwhile
    }
  }
  return files
}

// styleLinks returns the tags that link the stylesheets files from Vite's dev server. Vite's
// client finds them by data-vite-dev-id and leaves updating them to their own hot updates.
function styleLinks(files) {
  const { base } = server.config
  let tags = ''
  for (const file of files) {
    tags += `<link rel="stylesheet" href="${attribute(base + encodeURI(devPath(file).slice(1)))}" data-vite-dev-id="${attribute(file)}">`
  }
  return tags
}

// checkedStyles are the stylesheets the pages of the last SSR bundle link, which the next build
// checks while it runs, see ops.ssr.
let checkedStyles = []

// checkStyles has the client environment of the dev server transform each stylesheet of files, as
// the browser gets it, and returns the error of the first that fails, or null.
async function checkStyles(files) {
  const env = server.environments.client
  for (const file of files) {
    // The watcher of the dev server may not have seen an edit yet.
    for (const mod of env.moduleGraph.getModulesByFile(file) ?? []) env.moduleGraph.invalidateModule(mod)
    try {
      await env.transformRequest(devPath(file))
    } catch (err) {
      return new Error(`${err?.plugin ? `[plugin ${err.plugin}] ` : ''}${err?.id ?? file}\n${message(err)}`)
    }
  }
  return null
}

// devPath returns the path of file on the dev server, below its base.
function devPath(file) {
  // Vite writes root with forward slashes, also on Windows, where a file has backslashes, and
  // wants /@fs/C:/dir/file for a file outside the root.
  const rel = path.relative(server.config.root, file)
  const inside = rel !== '' && rel !== '..' && !rel.startsWith('..' + path.sep) && !path.isAbsolute(rel)
  return '/' + (inside ? rel.split(path.sep).join('/') : '@fs/' + file.split(path.sep).join('/').replace(/^\//, ''))
}

function attribute(value) {
  return value.replaceAll('&', '&amp;').replaceAll('"', '&quot;').replaceAll('<', '&lt;').replaceAll('>', '&gt;')
}

// devLoad loads id in the client environment of Vite's dev server and returns the code. It waits
// for a restart that runs, and tries again on the new server when one came in between.
async function devLoad(id) {
  if (!server) throw new Error(`loading ${id}: Vite's dev server is not running`)
  for (;;) {
    await restartsDone()
    const begun = restarts.begun
    let result
    try {
      result = await server.environments.client.pluginContainer.load(id)
    } catch (err) {
      if (restarts.begun === begun && !restarts.running) throw err
      continue
    }
    if (result == null) throw new Error(`Vite's dev server cannot load ${id}`)
    return typeof result === 'string' ? result : result.code
  }
}

// createBuilder loads the application's Vite config with inline added to it.
async function createBuilder(inline) {
  const builder = await vite.createBuilder({ root, logLevel: 'warn', customLogger: logger, ...inline })
  checkPlugin(builder.config)
  return builder
}

function checkPlugin(config) {
  if (!config.configFile) {
    throw new Error(
      'the application has no vite.config.ts, create it:\n\n' +
        "\timport { defineConfig } from 'vite'\n\timport react from '@vitejs/plugin-react'\n\timport tifa from './.tifa/vite.js'\n\n" +
        '\texport default defineConfig({ plugins: [tifa(), react()] })',
    )
  }
  if (!config.plugins.some((p) => p.name === 'tifa')) {
    const file = path.relative(root, config.configFile)
    throw new Error(
      `${file} does not use the tifa plugin, add it:\n\n` +
        "\timport tifa from './.tifa/vite.js'\n\texport default defineConfig({ plugins: [tifa(), react()] })",
    )
  }
}

function message(err) {
  if (!(err instanceof Error)) return String(err)
  let text = err.message
  if (err.frame && !text.includes(err.frame)) text += '\n' + err.frame
  return text
}

const lines = readline.createInterface({ input: process.stdin })
let queue = Promise.resolve()
lines.on('line', (line) => {
  const request = JSON.parse(line)
  queue = queue.then(async () => {
    try {
      answer({ id: request.id, ...(await ops[request.op](request)) })
    } catch (err) {
      answer({ id: request.id, error: message(err) })
    }
  })
})
lines.on('close', async () => {
  // Exiting stops the worker. It may drop the end of what the worker printed.
  setTimeout(() => process.exit(0), closeTimeout)
  await queue
  await Promise.all([ssrWorker?.close(), ...retiring])
  runner?.close()
  await server?.close()
  // Node writes to a pipe in the background, and exit drops what it has not written yet.
  await Promise.all([written(process.stdout), written(process.stderr)])
  await finish()
  process.exit(0)
})

// written waits until stream has written out all it was given: the callback of a write runs
// after the writes before it.
function written(stream) {
  return new Promise((resolve) => stream.write('', resolve))
}
