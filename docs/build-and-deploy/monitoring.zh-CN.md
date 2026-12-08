---
summary: '用 `tifa.Stats()` 监控运行中的应用：VM 池、渲染记忆、Go 运行时和进程的每个数字是什么意思，数字不对时怎么办，每个路由的计数，`tifa.AddStats`，给 Prometheus 的指标路由，多久读一次'
description: '从数字判断机器是否需要更多 CPU、更多内存或更大的渲染记忆，并用自己的统计数字喂给 Prometheus 指标。'
audience: app
order: 25
translatedFrom: 15e368aba93e
read_when:
  - '用 Prometheus 或其他监控系统观察上线应用的 VM 池和渲染记忆 memo'
  - '根据这些数判断机器是否需要更多 CPU、更大的 `ssr.memo_size` 或更多 `ssr.vm_memory`'
  - '某个页面命中渲染记忆 memo 的次数比你预想的少，或者 `SamePage` 在增长'
  - '把某个库（比如 SQLite）或你自己代码的统计加进 `tifa.Stats()`'
---

# 监控和 Prometheus 指标 {#monitoring-and-prometheus-metrics}

`tifa.Stats()` 是监控 Tifa 应用的办法：它告诉你程序有多忙，[渲染记忆 memo](../reference/memo.zh-CN.md) 省下了多少渲染，Go 运行时用了多少内存和 CPU，还有你的应用为它用的库和自己的代码加上的统计。在你自己的一个路由里读它，按你的监控系统要的格式写出来（比如 Prometheus 指标），在应用变慢、机器显得太小或太大时看一看。Tifa 自己没有指标路由，`/healthz` 健康检查见[用 systemd 手动部署](deploy-by-hand.zh-CN.md#health-check)。

## 它返回什么 {#what-it-returns}

计数从程序启动开始累计。其他字段是你调用那一刻的状态。服务器启动之前和停止之后，`SSR` 和 `Memo` 是零，`App` 是空的，`Runtime` 和 `Process` 照常有值。没有页面的应用没有 VM。在 `tifa dev` 下，每次重新构建前端，VM 池的计数都会从零重新开始。

`SSR`，渲染页面的 VM 池：

| 字段 | 是什么 |
| --- | --- |
| `VMs` | 现在加载的 VM：最多 `ssr.vms` 个，替换一个长大的 VM 期间多一个，替换一个失败的 VM 期间少一个 |
| `Busy` | 现在正在渲染的 VM |
| `Queued` | 现在等 VM 的渲染，最多 `ssr.queue_limit` 个 |
| `Renders` | 在 VM 里运行过的渲染 |
| `Failed` | 失败的渲染：抛出异常、超过 `ssr.timeout` 或用光 `ssr.vm_memory` |
| `RenderTime` | 这些渲染一共花了多长时间。`RenderTime / Renders` 是平均值 |
| `Rejected` | 以 `ErrSSRBusy` 拒绝、回答 503 的渲染：队列满了，或者等得超过了 `ssr.wait_timeout` |
| `Replaced` | 因为长大而被替换的 VM：一次回收之后它占用超过 `ssr.vm_memory` 的一半 |
| `Memory` | VM 现在占用的字节数：每个 VM 上次回收之后的大小之和 |

`Memo`，渲染记忆 memo，以及它能长到多大：

| 字段 | 是什么 |
| --- | --- |
| `Entries` | 现在保存的页面和站点文件 |
| `Hits` | 用已保存的条目回答、没有渲染的请求 |
| `Misses` | 渲染了页面或生成了文件的请求 |
| `Shared` | 等了另一个请求同时开始的那次渲染的请求 |
| `Evictions` | 为了给别的条目腾地方而丢掉的条目，只命中过一次的先丢 |
| `SamePage` | 页面和同一个 URL 上一次渲染显示得一样的未命中：数据变了，页面没变。见 [SamePage](#samepage) |
| `Routes` | 每个路由各自的这些计数，见[每个路由的计数](#the-counts-of-each-route) |
| `MemoBytes` | memo 现在占用的字节数（结果里的一个字段，和 `Memo` 并列） |
| `MemoSize` | 它最多能占用多少，即 `ssr.memo_size`（也和 `Memo` 并列） |

304 在询问 memo 之前就回答了，不计入任何一项。导航数据（点击链接发出的请求）、`Memo = false` 的页面和带渲染时钟的请求不经过 memo，所以也不计入。`/sitemap.xml`、`/llms.txt`、`/llms-full.txt` 和页面的 `.md` 版本和页面一起计数：它们的一次未命中就是生成了一次文件。

`Runtime`，Go 运行时，从 `runtime/metrics` 读取，不会让程序停下来：

| 字段 | 是什么 |
| --- | --- |
| `Goroutines` | 现在的 goroutine 数 |
| `GOMAXPROCS` | 能同时运行 Go 代码的线程数 |
| `LiveHeapBytes` | 上一次回收之后留下的堆 |
| `HeapGoalBytes` | 堆长到多大时开始下一次回收 |
| `TotalMemoryBytes` | Go 运行时映射的全部内存：堆、栈和运行时自己用的。VM 也是 Go 内存 |
| `GCCycles` | 运行过的回收次数 |
| `GCPauses` | 回收让程序停下来的次数 |
| `GCPauseP50Time`、`GCPauseP99Time`、`GCPauseMaxTime` | 从启动以来这些停顿的中位数、第 99 百分位和最长的一次，向上取到运行时直方图所在的那一格 |
| `GOGC` | `GOGC`，关掉时是 `-1` |
| `GOMEMLIMITBytes` | `GOMEMLIMIT`，没有设置时是 `int64` 的最大值 |
| `CPUTime` | Go 代码和运行时用掉的 CPU 时间，截至上一次回收结束 |
| `GCCPUTime` | `CPUTime` 里回收用掉的部分 |

`CPUTime` 和 `GCCPUTime` 是运行时的估算，在每次回收结束时更新：拿它们互相比较，不要和 `top` 显示的 CPU 时间比。

`Process`，程序本身：

| 字段 | 是什么 |
| --- | --- |
| `PID` | 进程号 |
| `Started` | 什么时候启动的 |
| `UpTime` | 已经运行了多久 |
| `Module`、`Version` | 应用的模块和它的版本，和 `go version -m` 显示的一样 |
| `Revision`、`Modified` | 构建时的提交，以及当时有没有改动过的文件 |
| `Tifa` | 构建时用的 Tifa 版本 |
| `GoVersion` | 构建时用的 Go 版本 |

`App` 按名字保存你的应用加上的统计，见[加上某个库或应用自己的统计](#adding-the-stats-of-a-library-or-of-your-app)。

## 每个路由的计数 {#the-counts-of-each-route}

`Memo.Routes` 按路由保存 `Hits`、`Misses`、`Shared` 和 `SamePage`，键是 `c.Pattern()` 给出的路由模式，比如 `/store/products/{product}`。`Memo` 里的总数是它们的和。

- **多语言的页面是一个路由。** 路由模式不带语言前缀。
- **没有匹配到页面的 URL 计在 `""` 下。** 它的 404 页面每个请求都渲染，从不保存，所以每次都是一次未命中。
- **路由的错误页面计在这个路由下。** 失败的 `Load`，比如一个不存在的商品，给出的页面从不保存：每一个都是这个路由的一次未命中。
- **站点文件按名字计数。** `/sitemap.xml` 和它的各个部分都计为 `/sitemap.xml`，`/llms.txt` 和 `/llms-full.txt` 用各自的名字，页面的 `.md` 版本计在页面路由模式加 `.md` 下，比如 `/store/journal/{post}.md`。

路由只有你的应用注册过的那些，加上上面这些名字，所以这个 map 一直很小：`Routes` 在某个路由第一次被请求时多一项，从不按 URL 增长。

## SamePage {#samepage}

`SamePage` 计的是这样一次渲染：页面显示的内容和 memo 还保存着的同一个 URL 上一次渲染一样，数据却不同，所以 memo 只好渲染它。页面显示的内容，是它的 HTML 里把 `Load` 函数的数据带给浏览器的那些脚本之前的部分。

某个路由的 `SamePage` 接近它的 `Misses`，说明它的数据几乎每次请求都在变，而页面没变。常见原因是一个每次请求都不同的值：时间、随机值、遍历 Go map 拼出来的切片，或者没有 `ORDER BY` 的查询返回的行。程序不会在日志里说是哪个值：在 `tifa dev` 下把这个页面请求两次，或者用 `tifatest.StartPages` 测试它，两者都会说出哪些字段不同。改法见[每次请求都变的数据](../reference/memo.zh-CN.md#data-that-changes-on-every-request)。

读它时记住这几点：

- **它是一个计数，不是结论。** 页面只在浏览器里用到的数据，比如在 effect 里或只在浏览器里渲染的组件里用到的，也会计入。页面只在某些情况下显示的值也一样，比如库存低于 10 才显示。一次页面不显示的真实变化，比如中间有人下了一单，计一次。
- **它需要一个 memo 保存着的页面。** 第一次见到的 URL，或者页面已被 memo 丢掉的 URL，没有东西可比。`ssr.memo_size: 0` 时它一直是零。
- **它和这个 URL 的上一次渲染比，不管是谁请求的。** 两个会话不同的访客请求同一个 URL，页面显示得一样时也会计入。

代价：每个进入 memo 的页面要对它显示的内容算一次哈希，100 KB 的页面不到 10 微秒，而一次渲染要几毫秒。命中不多花任何代价。memo 在每个条目上存这个哈希，并为每个 URL 记下哪个条目是它的上一次渲染，每个条目几十字节加上 URL，不算在 `ssr.memo_size` 里。memo 丢掉一个条目时连它的 URL 一起丢掉，所以它记住的 URL 永远不会比它保存的页面多。

## 看什么，做什么 {#what-to-look-at-and-what-to-do}

| 你看到什么 | 它意味着什么 | 该怎么做 |
| --- | --- | --- |
| `Rejected` 在增长 | 渲染发现队列满了，或者等得超过了 `ssr.wait_timeout`，得到 503 | 增加 CPU 和 `ssr.vms`，或者减少渲染：见[为机器定大小](../reference/performance.zh-CN.md#sizing-a-machine)和[渲染队列](tuning.zh-CN.md#render-queue) |
| `Busy` 大部分时间等于 `VMs`，`Queued` 大于 0 | 每个 VM 都在渲染，别的在等 | 同上：程序到了它的极限 |
| `RenderTime / Renders` 在增长（在 Prometheus 里是 `rate(tifa_render_seconds_total[5m]) / rate(tifa_renders_total[5m])`） | 平均一次渲染变慢了 | 找出变慢的页面：每个路由的 `Misses` 说明哪些页面渲染得最多 |
| `Failed` 在增长 | 渲染抛错、超过 `ssr.timeout` 或用光 `ssr.vm_memory` | 日志里有每一次失败 |
| `Memory` 一直在涨，或者 `Replaced` 在增长 | VM 在每次回收之后占用得更多，占用超过 `ssr.vm_memory` 一半的 VM 会被换掉 | 找出页面保留了什么，或者应用里的泄漏。如果 VM 在几分钟之内又被换掉，请调高 `ssr.vm_memory`（见[内存](../reference/performance.zh-CN.md#memory)） |
| `Hits` 比 `Misses` 少很多 | memo 渲染了大部分页面 | 看 `Routes`：找出未命中最多的路由，再看下面两行 |
| 某个路由的 `SamePage` 接近它的 `Misses` | 它的数据每次请求都变，页面却没变 | 用 `tifa dev` 或 `tifatest.StartPages` 找出那个值，然后改 `Load`：见[每次请求都变的数据](../reference/memo.zh-CN.md#data-that-changes-on-every-request) |
| `Evictions` 在增长，`MemoBytes` 接近 `MemoSize` | memo 在页面被再次请求之前就把它们丢掉了 | 调大 `ssr.memo_size` |

有些未命中是正常的。每个 URL 的第一次请求要渲染，一次写入会改变显示它的那些页面的数据，一个之前没人搜过的搜索词或没人翻到过的页码就是一个新页面。

## 加上某个库或应用自己的统计 {#adding-the-stats-of-a-library-or-of-your-app}

在 `OnStart` 里调用一次就加上一组统计。库提供一个返回它的统计的函数，你用库的名字给这组统计命名：

```go
// app/hooks.go
func OnStart(ctx context.Context) error {
	// ...打开数据库...
	tifa.AddStats("sqlite", func(ctx context.Context) (any, error) { return sqlite.Stats(), nil })
	return nil
}
```

- **Tifa 只在读统计时调用这个函数，** 从不为某个请求调用，给它的 context 大约一秒后结束。出错、panic 或没在时限内返回，只会显示在这一组里，写成 `tifa.StatsError{Error: "..."}`，其他组照常返回。要快速返回：不要做可能等锁的查询。
- **一个库一组，** 用库的名字，里面是整个进程的数。你自己代码的统计用你自己起的名字，比如 `cache-users` 和 `cache-orders`。名字只能有小写字母、数字、`-`、`_` 和 `.`，并以字母开头。
- **返回普通的 struct。** 这一组用 `encoding/json` 写出，字段保留 Go 的名字：不要加 json tag。单位写在类型和名字里：`time.Duration` 的字段叫 `...Time` 或 `...Duration`（写成纳秒），字节数叫 `...Bytes`，时刻用 `time.Time`。计数从进程启动起只增不减，其他数都是现在的值。
- **`OnStart` 加的只管到服务器停止。** Tifa 在 `OnStart` 运行之前和服务器停止时清掉所有组。
- **同一个名字再加一次，就替换掉原来那组，** 所以测试想调几次 `OnStart` 都行。函数传 nil 就删掉这一组。

下面这些情况 `AddStats` 会在程序启动时 panic：用了 Tifa 自己的名字（`ssr`、`memo`、`runtime`、`process`），名字里有别的字符，以及服务器开始监听之后才调用。

在 Go 里，这一组就是 `tifa.Stats().App["sqlite"]`，即你的函数返回的值。写成 JSON 时，`tifa.Stats()` 每组一个键：`ssr`、`memo`（带 `MemoBytes` 和 `MemoSize`）、`runtime`、`process`，然后按名字排你加的组：

```text
{
  "ssr": {"VMs": 4, "Busy": 1, ...},
  "memo": {"Entries": 120, "Hits": 5130, ..., "MemoBytes": 9437184, "MemoSize": 67108864},
  "runtime": {"Goroutines": 31, "GOMAXPROCS": 4, ...},
  "process": {"PID": 812, "Started": "2026-12-01T09:12:03Z", ...},
  "sqlite": {...}
}
```

某一组的值写不成 JSON 时，这一组显示它的错误 `{"Error": "..."}`，其他组照常返回。

## 给 Prometheus 的指标路由 {#a-metrics-route-for-prometheus}

这个路由用 Prometheus 读取的文本格式写出这些数，不用任何库，每个路由的计数放在 `route` 标签下：

```go
// app/metrics/route.go
package metrics

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/liustack/tifa"
)

func GET(c *tifa.Ctx) error {
	s := tifa.Stats()
	var b strings.Builder
	metric := func(name, kind, help string, value float64) {
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s %s\n%s %g\n", name, help, name, kind, name, value)
	}
	metric("tifa_vms", "gauge", "VMs loaded.", float64(s.SSR.VMs))
	metric("tifa_vms_busy", "gauge", "VMs rendering.", float64(s.SSR.Busy))
	metric("tifa_renders_queued", "gauge", "Renders waiting for a VM.", float64(s.SSR.Queued))
	metric("tifa_renders_total", "counter", "Renders that ran in a VM.", float64(s.SSR.Renders))
	metric("tifa_renders_failed_total", "counter", "Renders that failed.", float64(s.SSR.Failed))
	metric("tifa_render_seconds_total", "counter", "Time the renders took.", s.SSR.RenderTime.Seconds())
	metric("tifa_renders_rejected_total", "counter", "Renders answered 503 as busy.", float64(s.SSR.Rejected))
	metric("tifa_vms_replaced_total", "counter", "VMs replaced because they grew.", float64(s.SSR.Replaced))
	metric("tifa_vms_memory_bytes", "gauge", "Bytes the VMs hold after their last GC.", float64(s.SSR.Memory))
	metric("tifa_memo_entries", "gauge", "Entries kept.", float64(s.Memo.Entries))
	metric("tifa_memo_hits_total", "counter", "Answered from an entry.", float64(s.Memo.Hits))
	metric("tifa_memo_misses_total", "counter", "Rendered by the request.", float64(s.Memo.Misses))
	metric("tifa_memo_shared_total", "counter", "Waited for another request.", float64(s.Memo.Shared))
	metric("tifa_memo_evictions_total", "counter", "Dropped to make room for another.", float64(s.Memo.Evictions))
	metric("tifa_memo_same_page_total", "counter", "Rendered again for other data, and the page came out the same.", float64(s.Memo.SamePage))
	metric("tifa_memo_bytes", "gauge", "Bytes the render memo holds.", float64(s.MemoBytes))
	metric("tifa_memo_size_bytes", "gauge", "Bytes the render memo may hold.", float64(s.MemoSize))
	// The counts of each route, under a route label, the routes in the order of their names.
	routes := slices.Sorted(maps.Keys(s.Memo.Routes))
	label := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)
	byRoute := func(name, help string, value func(tifa.MemoRouteStats) uint64) {
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s counter\n", name, help, name)
		for _, route := range routes {
			fmt.Fprintf(&b, "%s{route=\"%s\"} %d\n", name, label.Replace(route), value(s.Memo.Routes[route]))
		}
	}
	byRoute("tifa_memo_route_hits_total", "Answered from an entry, by route.", func(r tifa.MemoRouteStats) uint64 { return r.Hits })
	byRoute("tifa_memo_route_misses_total", "Rendered by the request, by route.", func(r tifa.MemoRouteStats) uint64 { return r.Misses })
	byRoute("tifa_memo_route_shared_total", "Waited for another request, by route.", func(r tifa.MemoRouteStats) uint64 { return r.Shared })
	byRoute("tifa_memo_route_same_page_total", "Rendered again for other data, and the page came out the same, by route.", func(r tifa.MemoRouteStats) uint64 { return r.SamePage })
	c.SetHeader("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	_, err := io.WriteString(c.Writer(), b.String())
	return err
}
```

- 已经在用 `client_golang` 的应用，可以改写一个 `prometheus.Collector`，它的 `Collect` 读一次 `tifa.Stats()`，用 `prometheus.MustNewConstMetric` 发送每个值，把路由作为一个标签。
- 这些数字不说明访客的情况，但能说明程序有多忙、在服务哪些页面。不要把这个路由暴露给公众：让前面的代理拒绝来自外部的 `/metrics`，或者在处理函数里检查一个令牌。
- 每次程序启动，计数都从零开始，Prometheus 把这读作一次重启，和部署之后一样。

## 在程序所在的机器上读它 {#reading-a-running-program-on-its-machine}

把 `server.debug_socket` 设成一个路径，程序就在那里打开一个只有它自己的用户能打开的 Unix socket（权限 `0600`），在上面用 `tifa.Stats()` 的 JSON 回答 `GET /stats`。每个程序都有的 `stats` 命令读同一个设置，打印这份 JSON：

```sh
SERVER_DEBUG_SOCKET=/run/shop/debug.sock ./shop &
SERVER_DEBUG_SOCKET=/run/shop/debug.sock ./shop stats
```

- 默认关闭：手动运行或在容器里运行的程序，不会打开没人要它打开的东西。
- [`tifa deploy setup`](deploy-setup.zh-CN.md#the-settings-setup-writes-into-env) 在应用的 `.env` 里打开它，写的是 `SERVER_DEBUG_SOCKET=/run/user/<tifa 的 uid>/tifa-<app>/debug.sock`。[`tifa deploy status` 和 `tifa deploy stats`](deploy-operate.zh-CN.md#what-the-program-says-about-itself) 通过 ssh 在服务的文件夹里运行 `stats`，所以它读的是同一个 `.env`：`status` 的检查说该改什么，`stats` 显示每一个数。要在服务器上关掉它，运行 `go tool tifa deploy env unset SERVER_DEBUG_SOCKET`。
- 它只读，别的什么都不回答。它不在网站地址下面占路由，也不占端口，所以访客永远碰不到它。谁能以程序的用户登录，谁就能读它。
- 启动时，会删掉一个程序死掉时留下的 socket 文件。如果路径上有另一个程序在回答，或者路径是一个不是 socket 的文件，程序就不启动，并说明原因。程序停止时文件会被删掉。
- Windows 10 及以后的版本上也能用。
- 用 Prometheus 抓取的团队继续用上面的路由：socket 不会给它新东西。

## 多久读一次 {#how-often-to-read-it}

计数是原子的，读取条目数和 VM 数需要一把很短的锁，`runtime/metrics` 几微秒就能读完而且不会让程序停下来，所以像 Prometheus 那样每隔几秒读一次，花销小到测不出来。每次调用都重新建一份路由的 map，一个有几十个路由的应用是几百字节，还会同时调用 `tifa.AddStats` 加上的函数，所以耗时取决于其中最慢的那个，最多一秒。从很多请求里同时调用也安全，但不该放在每个页面都要走的路径上。
