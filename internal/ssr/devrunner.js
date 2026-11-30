// The end of the module runner of Vite (vite/module-runner) under tifa dev with TIFA_DEV_SSR=runner,
// in place of its export line. devvm.go runs the runner and this as one module: the names the
// export line exported are in scope here.
//
// A dev VM imports the server modules of the app from Vite's dev server: __tifa_vite(name, data)
// asks the runner endpoint of the driver (see runnerEndpoint in js/vite/driver.mjs) and gives a
// promise of the answer's JSON text, __tifa_eval(code, id, params) compiles the code of a module
// into an async function of params. Both are Go functions only dev VMs have.
if (__tifaNoTextDecoder) delete globalThis.TextDecoder
const __tifaKeys = [ssrModuleExportsKey, ssrImportMetaKey, ssrImportKey, ssrDynamicImportKey, ssrExportAllKey, ssrExportNameKey]
const __tifaRunner = new ModuleRunner(
  {
    hmr: false,
    sourcemapInterceptor: false,
    transport: {
      invoke(payload) {
        const { name, data } = payload.data
        // The VM keeps a module until tifa dev says it changed, see update.
        if (name === 'fetchModule' && data[2] && data[2].cached) return Promise.resolve({ result: { cache: true } })
        return __tifa_vite(name, JSON.stringify(data)).then(JSON.parse)
      },
    },
  },
  {
    // The code starts on the line after the one that opens the function, see __tifa_eval.
    startOffset: 1,
    async runInlinedModule(context, code, mod) {
      const run = __tifa_eval(code, mod.id || mod.url, __tifaKeys.join(','))
      await run(...__tifaKeys.map((key) => context[key]))
      Object.seal(context[ssrModuleExportsKey])
    },
    runExternalModule(file) {
      return Promise.reject(new Error(`${file} was left to Node by Vite, and pages render without Node`))
    },
  },
)
const __tifaEntry = '/.tifa/server.ts'
// __tifaImport imports the entry. React DOM's browser renderer, which the optimized dependencies of
// TanStack Router import, makes a MessageChannel as it loads and uses it only to stream, which a
// render of tifa does not: the SSR bundle leaves that module out, the module runner runs it. A
// stand-in that throws when it is used exists while the modules load.
async function __tifaImport() {
  const missing = typeof MessageChannel === 'undefined'
  if (missing) {
    globalThis.MessageChannel = class MessageChannel {
      constructor() {
        const port = () => ({
          postMessage() {
            throw new TypeError('MessageChannel is not available in the server render')
          },
          close() {},
        })
        this.port1 = port()
        this.port2 = port()
      }
    }
  }
  try {
    return await __tifaRunner.import(__tifaEntry)
  } finally {
    if (missing) delete globalThis.MessageChannel
  }
}
Object.defineProperty(globalThis, '__tifa_dev', {
  value: Object.freeze({
    // load imports the server entry, which defines startRender.
    load: __tifaImport,
    // update drops the modules of ids, and the modules that import them up to the entry, then
    // imports the entry again: no module keeps what an older one exported.
    update(ids) {
      const modules = __tifaRunner.evaluatedModules
      const seen = new Set()
      const drop = (id) => {
        if (seen.has(id)) return
        seen.add(id)
        const node = modules.getModuleById(id)
        if (!node) return
        modules.invalidateModule(node)
        for (const importer of node.importers) drop(importer)
      }
      for (const id of JSON.parse(ids)) drop(id)
      return __tifaImport()
    },
  }),
})
