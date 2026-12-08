English · [简体中文](README.zh-CN.md)

# Shanhai Workbench: a Tifa example app

Two sides of one small shop, in one program.

- **The workbench**, for the shop owner: two shops, an order list of 25 rows a page with product photos, to sort, search and filter by status, date, carrier and amount, with rows to select and export, order details with a log of what happened, internal notes, payment and invoice, a stock check, a packing list, the way of the parcel, a shipping form and a dialog to change where an order goes, and a sales stats page with charts, a table of every product with sparklines, a heatmap of when orders come, carriers, dispatch times and the best customers. Each shop has its products, with a page to change the price, the stock and the title and description in both languages, and the first shop sells those of the storefront. After you ship an order the list and the stats update with it.
- **The storefront**, for customers, in English and Chinese: a category menu and a cart drawer on every page, a home page with a carousel and tabs of best sellers, a product list with search, facets with counts, quick filters, chosen conditions, a grid and list view and a quick view of each product, product pages with a photo gallery, the whole specification, a comparison with similar products, reviews in pages with photos and replies from the shop, questions and products to buy together, coupons and suggestions around a cart kept in the program's memory with its ID in a cookie, a checkout with a long form, and a journal of articles in Markdown with highlighted code. Prices are in yuan or dollars, and dates and numbers follow the language.

The two sides share their data. A checkout in the storefront becomes the next order of the first shop. Every order takes its pieces from the stock of its shop, a checkout and an order placed in the workbench alike, and an order of more than is left is refused. A change to a product in the workbench shows in the storefront on its next request.

Pages are rendered to complete HTML on the server. After the browser takes over, it moves between pages on its own. Data lives in process memory and resets on restart.

The interface looks like a printed catalogue: thin lines, numbered products and their details in plain sight. Every product has three photos, of itself, a close detail and in use, stored as AVIF at 160, 480 and 1200 pixels wide. A product in another colour shares the photos of the one it is made from. Latin headings use Newsreader, bundled with the app. Chinese headings and body text use the system fonts. The interface is built with Tailwind CSS and shadcn/ui, the order list with TanStack Table, the forms with react-hook-form and zod, the charts with recharts, and the numbers tween with react-spring. The storefront is translated with i18next, and the journal is rendered with react-markdown, with code highlighted by highlight.js.

It shows what a Tifa app looks like: how folders are grouped by business area, how Go prepares data for pages, and how React components read that data.

## Run it

Run in the `examples/shop` folder. You need Go 1.27, Node 20.19 or 22.12 and later, and pnpm. The build bundles the front end with Vite on Node, and the built `bin/shop` runs without Node:

```sh
pnpm install --frozen-lockfile
go tool tifa build
./bin/shop
```

Open <http://127.0.0.1:9527>. It sends you to the sign-in page, and after you sign in, to the order list of the first shop. The storefront is at <http://127.0.0.1:9527/store> and, in Chinese, <http://127.0.0.1:9527/zh-CN/store>. Use `./bin/shop --server-addr 127.0.0.1:9528` to change the port. `bin/shop` is a single executable with the frontend output embedded, so you can copy it to another machine and run it there.

Checks and tests, with one command:

```sh
go tool tifa check
```

## Sign in

The workbench is for the owner, so every page under `/projects` needs a sign-in. The storefront does not. The demo account is:

| E-mail | Password |
| --- | --- |
| `owner@shanhai.example` | `shanhai-demo` |

A visitor who is not signed in is sent to `/login?next=...` by `OnRequest` in `app/hooks.go`, and goes back to the page they asked for after signing in. The top bar and the sidebar show the name (the Layout data is the same for everyone, and the name comes from the session in the browser) and the top bar has a sign-out button or a link to sign in, with `SignedIn`, `SignedOut` and `useSession` from `tifa/client`. The app never calls `tifa.SetSessionStore`, so sessions live in the memory of the process and a restart signs everyone out. The password is checked against a bcrypt hash in `session.go`, where a real shop would read it from its database.

To look at the workbench without signing in, start the program with `SHOP_OPEN=1`. The comparison with Next.js and TanStack Start and the benchmarks of the pages use it, since they cannot sign in. It lets in the whole workbench, writes such as shipping an order included, so use it only for the comparison and the benchmarks and never set it on a server.

## Folders

```text
options.go                     the option shop.open
session.go                     the session type, the demo account and the password check
components/                    shadcn/ui components in ui/ and the hooks they use in hooks/, imported as @/components/...
public/robots.txt              served at /robots.txt: keeps crawlers out of the search results and the filtered product lists
app/
  hooks.go                     OnStart sets the sitemap, OnRequest keeps visitors who are not signed in out of the workbench and the metrics, OnError logs unexpected errors
  setup.ts                     the currency and date formats of the storefront texts, run before the first render in the server and in the browser
  sitemap.go                   the products, the journal posts and the storefront sections for /sitemap.xml and /llms.txt, without the workbench, the cart and the checkout
  route.go  layout.tsx         root Layout of the workbench: sidebar, top bar, document shell and site-wide 404, and a GET that redirects / to the first shop
  account.tsx                  who is signed in, in the top bar, and the sign-out button
  login/                       /login: layout_.tsx without the workbench around it, the form, and the POST that signs in
  logout/                      /logout: the POST that signs out
  metrics/                     /metrics: tifa.Stats for Prometheus, as docs/build-and-deploy/monitoring.md of Tifa writes it, for signed-in staff
  styles.css                   Tailwind CSS and the shop's theme
  format.ts                    money and times in English, in the shop's time zone
  animated-number.tsx          numbers that tween when the data changes
  projects/
    project.go                 shop domain: types, the count of orders waiting to ship, storage
    project+/                  /projects/{project}
      route.go  layout.tsx  page.tsx   shop Layout (shop name, orders waiting to ship, shop notes, links to orders and stats) and the order list, whose filters, sort and page are in the query string
      columns.tsx              the columns of the order list
      orders/
        order.go  shipping.go  order domain: list, details, shipping and recipient rules
        storage.go             the orders in memory, with the indexes and running totals the pages read
        stats.go               sales of the last thirty days, and how each carrier did
        route.go               /projects/{project}/orders: POST places an order
        order+/                /projects/{project}/orders/{order}: order details, POST ships, PATCH changes the recipient, PUT puts a note on it
          ship-form.tsx  recipient-dialog.tsx  items.tsx  notes.tsx  activity.tsx  side-cards.tsx
        detail.go              what an order page shows beside the order: payment, log, notes, packing list
        create.go  weekend.go  placing an order, which takes its stock, and the products of the second shop
      stats/                   /projects/{project}/stats: sales stats
        revenue-chart.client.tsx  products-chart.client.tsx    the charts, loaded in the browser only
        panels.tsx             the product table, order heatmap, carriers, customers and recent orders
      products/                /projects/{project}/products: the products of the shop, with their price and stock (the first shop has those of the storefront)
        product+/              /projects/{project}/products/{product}: the edit form, PATCH saves it
  store/                       /store in English and /zh-CN/store in Chinese: the folder has `_locales/`, so it is an area with two languages
    storekit/                  what the storefront shares: its two languages, their currency and time zone, prices
    _locales/                  the texts of each language, zh-CN.json and en-US.json
    layout_.tsx                the storefront Layout (category menu, search, language switch, cart drawer, footer) without the workbench around it
    route.go  page.tsx         the home page and the Layout function
    i18n.ts                    the formatters of money and dates for the texts, page titles
    product-card.tsx           the product card of every list, product photos and prices
    images.ts  images/         the product, home page and journal photos, in AVIF
    mine/                      /store/mine: GET gives the visitor's cart and recently viewed products, POST remembers a product
    products/
      product.go  catalogue.go  review.go    catalogue domain: products, search, filters and their counts, reviews, specifications, recently viewed
      edit.go                  the edits of the workbench, the stock and the lines orders take from the catalogue
      route.go  page.tsx       product list, filters in the query string
      filter-schema.ts         the zod schema of the filter form
      product+/                /store/products/{product}: product page, POST adds to the cart
    cart/
      cart.go  checkout.go     cart domain: lines, coupons, delivery, the checks of an order, placing it as an order of the first shop
      recent.go                carts and placed orders kept in memory, with a limit and an expiry
      route.go  page.tsx       /store/cart: PATCH changes a quantity, POST applies a coupon
    checkout/                  /store/checkout: the order form, POST places the order
      checkout-schema.ts       the zod schema of the order, with the same rules as Order.Validate
    journal/
      post.go  posts/          journal domain: articles in Markdown, one file per language
      markdown.tsx             Markdown with GitHub tables and highlighted code
      post+/                   /store/journal/{post}
```

Each domain sits in its folder under `app/`, next to the pages that show it, with its tests: `app/projects` holds the shop domain, and `app/projects/project+/orders` the order domain, one level above the folder of one order rather than inside it. The root package holds only the hooks, the session and the option `shop.open`. Storage is in memory with demo data, standing in for database tables, and changes are lost on restart. A folder under `app/` with a `route.go`, `page.tsx` or `layout.tsx` is a segment of the URL. The others, such as `storekit/`, `_locales/` and `images/`, hold code and files for the rest. `route.go` holds every Go name of a folder: `Load`, which calls the domain packages, the `Layout` function of the shop and storefront folders, and the order page's `POST` and `PATCH`, whose inputs check themselves with `Validate`. `page.tsx` holds the UI and reads the result of `Load` through `./route.gen`. The order and stats pages read their shop through the shop Layout with `tifa.Use(c, project.Layout)`. `app/route.go` holds the root Layout, and its `GET` redirects `/` to the shop `studio`, so `/` is an API route. The shop domain counts the orders waiting to ship, so `projects` imports `orders`, and `orders` imports neither `projects` nor the pages. See [Philosophy](../../docs/start/philosophy.md) for why, and [Project structure](../../docs/start/structure.md) for which way imports may go.

Go sends times as instants, and pages format them with `Intl` in the shop's time zone, which the shop Layout passes along. A browser in another zone shows the same times as the server render.

`app/store` has a `_locales` folder with `zh-CN.json` and `en-US.json`, so every page below it exists in both languages. English is the default (`i18n.default` in `tifa.yaml`) and has no prefix: `/store/cart`. Chinese is under `/zh-CN/store/cart`. The workbench under `/projects` is outside the area, has no `_locales`, and is in English, the default language. Tifa takes the language off the URL before matching, so the pages and links are written without it: `to="/store/cart"` becomes `/zh-CN/store/cart` on a Chinese page. Go reads the language with `c.Language()`, loads the texts in that language and the prices in its currency, and the storefront Layout passes it along with the currency and time zone. React reads it with `useLanguage()`. The texts come from the `tifa/i18n` adapter, in the namespace `store`, and `i18n.ts` adds the money and date formats to it: i18next formats money, dates and plurals with `Intl`. The checks of a form live twice with the same rules: a zod schema in the browser and `Validate` in Go. Both give the same message keys, which the page translates. The catalogue domain is `products`, and `cart` imports it to price the lines.

Tifa writes `<html lang>`, so the root Layout sets no `lang`. It also links each page to the same page in both languages and to the English one as `x-default`, with the host from `site.url` in `tifa.yaml`. The language switch in the header reads the same list with `useAlternates()` and uses a plain `<a href>`, since the other language is another document. A path the store has no page for is a 404 inside the storefront Layout, in the language of the URL. `app/store` holds a `layout_.tsx`, so the store shows without the workbench, and the root Layout's `Layout` does not run for it: none of the workbench's data reaches the store's pages. `/store` is the English home page for every browser, and `/en-US/store` answers 308 to it. The shop does not guess a language from `Accept-Language`.

## The storefront and the render memo

The data of the storefront pages (products, journal, menu) is the same for every visitor, so the render memo (see [Render memo](../../docs/reference/memo.md)) reuses them: when the data of a page is the same as for an earlier request, the program skips the React render and sends the kept HTML. The `Load` still runs on every request, and the page does not use `const Cache` (which lets a CDN keep a page).

What belongs to one visitor is not in the page. The storefront Layout holds only the language, the menu and the price from which delivery is free. The cart in the header and the "recently viewed" rows come from `/store/mine`, which the browser asks for after the page has loaded and again after each change. A product page tells that route which product is open with a POST.

To see the render memo work, look at the headers of a page twice:

```sh
curl -si http://127.0.0.1:9527/store/journal | grep -i '^x-tifa-render'
```

The first answer says `X-Tifa-Render: vm`, the second `X-Tifa-Render: memo`.

## Things to try

- View the page source. The first 25 orders, the totals and the customer details are already in the HTML.
- Filter, search and sort the order list, and go to page 2. The filters, the sort and the page go into the URL, the server filters and sorts all the orders of the shop and cuts the page, and the counts on the tabs and under the table are those of what is left. Reload, or send the link: the same rows come back. Selecting rows and "Export page" (the rows on screen) happen in the browser.
- Open "Shop notes", then go to an order's details. The notes stay open. Switch to the other shop: the shop notes close.
- Collapse the sidebar and reload. The server renders it collapsed, because the state is kept in a cookie.
- Watch the Network tab in the developer tools: taking over the first page makes no extra data request, and each navigation makes at most one data request.
- Press "Confirm shipment" with the form empty, or with a tracking number that is too short. The browser shows the errors at once. Go checks the same rules again and returns its errors field by field when a request gets past the browser.
- Ship an order. Its status, the shop's count of orders waiting to ship and the list totals when you go back all update together.
- Change the recipient of an order waiting to ship with "Edit delivery details". Once the order has shipped, the button is disabled and Go refuses the change.
- Open the stats page and switch between 7 and 30 days. The key numbers come in the HTML. The charts load and draw only in the browser, and until then the HTML holds a placeholder of the same height. Their code is fetched only when a stats page opens.
- Open `/projects/studio/orders/SH-0000`, `/projects/nope` and `/nowhere`. The three 404s show at the order level, the root Layout level and the whole page.
- Switch the storefront between English and 中文. Prices change between yuan and dollars, and dates, review counts and delivery days follow the language.
- Search and filter the product list. The filters go into the URL, so a filtered list can be shared and the server renders it as it is. Set a minimum price above the maximum: the form refuses before sending anything.
- Add a product to the cart in a colour, change quantities in the cart and try the codes `SHANHAI10` and `WELCOME30`. The first change gives you a cart of your own. It is kept in the program's memory, and a cookie holds only its ID. When a change fails, for example with the network down, its message shows under the line.
- In the first shop, open Products and change the price or the English title of a product, then open it in the storefront. The page shows the change at once. Look at its `X-Tifa-Render` header twice: the first answer after the change is `vm`, the next `memo`. The render memo follows the data, with no code in the app to clear it.
- Place an order in the storefront. It shows in the order list of the first shop with the next number, and the stock of each of its products goes down in Products. Then put a product in the cart, lower its stock in Products below the quantity in the cart, and check out: the order is refused and nothing changes.
- Place an order, then open its confirmation in a private window. It answers 404: only the cart that placed an order sees it, since the page shows an email address.
- Check out with an empty form, a postal code of the wrong shape, or a card number that fails the check digit. The errors show field by field, and Go returns the same ones when a request gets past the browser.
- Open a product page, then the product list. "Recently viewed" shows the product, which the browser fetched from `/store/mine` after the page loaded, while the page itself came from the render memo.
- Open a journal article. The code blocks are highlighted in the HTML the server sends.

For more conventions, see [Generated files and app setup](../../docs/reference/generated-files.md) and [Folders, routes and static files](../../docs/start/app.md).
