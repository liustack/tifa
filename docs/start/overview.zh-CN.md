---
summary: 'Tifa 是什么，适合谁，一个页面和它的 Load 长什么样，文档怎样分组，以及从哪里开始'
description: 'Tifa 是 Go 全栈 Web 框架，页面用 React 写。看看它做什么、适合谁、文档怎样分组，再决定从哪里开始。'
audience: app
order: 1
translatedFrom: 98da963d4a70
read_when:
  - '第一次接触 Tifa，想知道它是什么、适不适合自己'
  - '在找一个在服务端渲染 React 页面、线上不需要 Node 的 Go 框架'
  - '不知道先读哪一篇文档，或者想找某个主题在哪里'
---

# Tifa 文档 {#tifa-docs}

用 Go 写后端、React 写页面。Tifa 在 Go 进程里渲染 React，把整个网站编译成一个可执行文件，拷到一台服务器上直接运行，或者用 `tifa deploy` 部署上去。线上不需要 Node，不需要进程管理器、反向代理和 Redis。

适合业务逻辑和数据都在 Go 里的 Go 开发者。也适合独立开发者和初创团队：想要一个真正的 React 应用，又不想在旁边养一整套服务。

Tifa 还在非常早期的阶段，接口会变，很多编译器优化还没做。

## 先看一眼 {#a-first-look}

每个页面一个目录，Go 负责取数，React 负责显示：

```go
// app/projects/project+/orders/order+/route.go  →  /projects/{project}/orders/{order}
func Load(c *tifa.Ctx) (orders.Order, error) {
	return orders.GetOrder(c.Param("project"), c.Param("order"))
}
```

```tsx
// app/projects/project+/orders/order+/page.tsx
import { page, type PageData } from './route.gen'

export default function OrderPage() {
  const order = page.useLoaderData() // typed from the Go return value
  return <h2>{order.id}</h2>
}

// title and meta tags are written into the HTML on the server
export const head = ({ loaderData }: { loaderData?: PageData }) => ({
  meta: [{ title: `Order ${loaderData?.id}` }],
})
```

Go 先运行页面的 `Load` 和每个 Layout 函数，再在进程里用 beastjs（一个纯 Go 写的 JavaScript 引擎）把 React 渲染成完整的 HTML。搜索引擎和链接预览能看到内容、标题和 meta 标签。到了浏览器里由 TanStack Router 接管，每次导航只请求一次数据。

## 文档怎样分组 {#how-the-docs-are-organized}

- [开始](tutorial.zh-CN.md)：一步一步做出第一个应用，再读怎样写应用、Tifa 遵循的想法，以及应用怎样布局。
- [页面与数据](../pages-and-data/routing.zh-CN.md)：路由、页面和它们加载的数据、样式、内容、会话、hooks、服务端渲染，以及怎样测试应用。
- [做法](../guides/forms.zh-CN.md)：应用大多需要的事的分步指南，比如表单、数据库、登录、上传、邮件、任务和多语言。
- [构建与部署](../build-and-deploy/create-app.zh-CN.md)：创建应用、写代码时怎样运行它、怎样检查和构建它，以及怎样把它放到服务器上。
- [参考](../reference/conventions.zh-CN.md)：一页看完应用的约定、渲染记忆怎样工作、Tifa 有多快、它能配合什么，以及每一项设置。

## 先要知道什么 {#what-you-should-know-first}

- **Go。** 路由、取数和业务逻辑都是 Go。需要 Go 1.27。
- **React 和 TypeScript。** 页面用 React 19.3 或更新的版本，用 TypeScript 写。`tifa new` 会替你装好 React。
- **构建要用 Node 和 pnpm。** `tifa dev` 和 `tifa build` 在 Node 上运行应用自己的 Vite，Node 要 20.19，或 22.12 及更新的版本，pnpm 要 10.16 或更新的版本。Node 只用来构建前端，你部署的程序用不着它。
- **Windows 也行。** `tifa new`、`tifa dev`、`tifa check` 和 `tifa build` 都能在 Windows（10 1809 及更新的版本）上运行。

## 下一步 {#next-steps}

- [教程：做一个待办应用](tutorial.zh-CN.md)：从 `tifa new` 到一个可执行文件，30 到 45 分钟。
- [文件夹、路由和静态文件](app.zh-CN.md)：应用里每个文件该放哪里。
- [设计理念](philosophy.zh-CN.md)：Tifa 应用为什么是这样的布局。
- [AGENTS.md 和编程 agent](agents.zh-CN.md)：在应用上用 Claude Code、Codex、Cursor 或别的编程 agent。

想马上试一下：

```sh
go run github.com/liustack/tifa/cmd/tifa@latest new myapp
cd myapp
go tool tifa dev     # http://127.0.0.1:9527
```
