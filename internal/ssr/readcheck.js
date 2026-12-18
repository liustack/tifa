// What tifa dev runs on each VM before the bundle: it wraps what reads the time or a random number,
// Date.now(), new Date() and Date() without a value, performance.now(), Math.random() and the secure
// random bytes of crypto, and what reads the local time of a date (getHours, toString and the like),
// so that each read is written down with its stack. The pool reads the list after each
// render with __tifa_reads__(), and names the places of the app's code in the warning of a page
// that renders differently each time. The reads themselves behave as before.
(function () {
  'use strict'
  const g = globalThis
  const found = []
  const seen = new Set()
  // sampled counts the reads of each call since the last list, so that a page that reads a date in a
  // loop pays for the stack of the first ones only.
  const sampled = new Map()

  // quiet counts the wrapped calls in progress whose own reads are not the app's: the host script
  // reads the clock for performance.now.
  let quiet = 0

  function __tifaReadRecord(call, kind) {
    if (quiet > 0 || found.length >= 64) return
    const n = (sampled.get(call) || 0) + 1
    sampled.set(call, n)
    if (n > 256) return
    const stack = String(new Error().stack)
      .split('\n')
      .filter((frame) => frame.trim() !== '' && !frame.includes('__tifaRead'))
      .slice(0, 16)
      .join('\n')
    // The same read from the same place counts once, so the reads of the framework in each render
    // do not crowd out those of the app.
    const key = call + '\n' + stack
    if (seen.has(key)) return
    seen.add(key)
    found.push({ call: call, kind: kind, stack: stack })
  }

  const RealDate = g.Date
  const now = RealDate.now
  Object.defineProperty(RealDate, 'now', {
    value: function now__tifaRead() {
      __tifaReadRecord('Date.now()', 'clock')
      return now.call(RealDate)
    },
    writable: true,
    configurable: true,
  })
  const WrappedDate = new Proxy(RealDate, {
    construct: function __tifaReadConstruct(target, args, newTarget) {
      if (args.length === 0) __tifaReadRecord('new Date()', 'clock')
      // new Date() gives the wrapper as newTarget, a subclass gives itself and keeps its prototype.
      return Reflect.construct(target, args, newTarget === WrappedDate ? target : newTarget)
    },
    apply: function __tifaReadApply(target, self, args) {
      __tifaReadRecord('Date()', 'clock')
      return Reflect.apply(target, self, args)
    },
  })
  g.Date = WrappedDate
  // A date names the wrapped Date as its constructor, so that code comparing the constructor of a
  // value with Date, as seroval does, sees a date as before.
  Object.defineProperty(RealDate.prototype, 'constructor', { value: WrappedDate, writable: true, configurable: true })

  const random = Math.random
  Object.defineProperty(Math, 'random', {
    value: function random__tifaRead() {
      __tifaReadRecord('Math.random()', 'random')
      return random.call(Math)
    },
    writable: true,
    configurable: true,
  })

  // crypto.getRandomValues and crypto.randomUUID of the host polyfills ask Go for the bytes.
  const bytes = g.__tifa_random_bytes__
  if (typeof bytes === 'function') {
    g.__tifa_random_bytes__ = function bytes__tifaRead(n) {
      __tifaReadRecord('crypto.getRandomValues() or crypto.randomUUID()', 'random')
      return bytes(n)
    }
  }

  // The local time of a date is UTC on the server and the zone of the user in the browser.
  for (const name of [
    'getFullYear', 'getMonth', 'getDate', 'getDay', 'getHours', 'getMinutes', 'getSeconds', 'getMilliseconds',
    'getTimezoneOffset', 'toString', 'toDateString', 'toTimeString',
  ]) {
    const real = RealDate.prototype[name]
    const call = 'Date.prototype.' + name + '()'
    Object.defineProperty(RealDate.prototype, name, {
      value: {
        [name + '__tifaRead']: function () {
          __tifaReadRecord(call, 'zone')
          return real.apply(this, arguments)
        },
      }[name + '__tifaRead'],
      writable: true,
      configurable: true,
    })
  }

  // performance.now comes with the bundle, so it is wrapped when the list is first taken, after the
  // bundle has loaded.
  let performanceWrapped = false
  function wrapPerformance() {
    performanceWrapped = true
    const perf = g.performance
    if (!perf || typeof perf.now !== 'function') return
    const real = perf.now
    try {
      Object.defineProperty(perf, 'now', {
        value: function now__tifaRead() {
          __tifaReadRecord('performance.now()', 'clock')
          quiet++
          try {
            return real.apply(this, arguments)
          } finally {
            quiet--
          }
        },
        writable: true,
        configurable: true,
      })
    } catch (e) {}
  }

  // setTimeout and setInterval of the host script register nothing, so a callback never runs on the
  // server. A call is written down so that tifa dev names where the app sets one, which is no read:
  // the pool leaves it out of the places that make a page render differently. They come with the
  // host script, so they are wrapped with performance.now.
  function wrapTimers() {
    for (const name of ['setTimeout', 'setInterval']) {
      const real = g[name]
      if (typeof real !== 'function') continue
      const call = name + '()'
      g[name] = {
        [name + '__tifaRead']: function () {
          __tifaReadRecord(call, 'timer')
          return real.apply(this, arguments)
        },
      }[name + '__tifaRead']
    }
  }

  Object.defineProperty(g, '__tifa_reads__', {
    value: function () {
      if (!performanceWrapped) {
        wrapPerformance()
        wrapTimers()
      }
      sampled.clear()
      const list = JSON.stringify(found)
      found.length = 0
      seen.clear()
      return list
    },
    configurable: true,
  })
})()
