// The whole site is one area. The links of the head are written as if it had one language.
export const head = () => ({
  links: [
    { rel: 'sitemap', type: 'application/xml', href: '/sitemap.xml' },
    { rel: 'alternate', type: 'application/rss+xml', href: '/rss.xml' },
    { rel: 'alternate', type: 'application/rss+xml', href: '/en-US/rss.xml' },
    { rel: 'alternate', hrefLang: 'zh-CN', href: '/' },
    { rel: 'alternate', hreflang: 'zh-CN', href: '/blog' },
    { rel: 'icon', href: '/x.svg' },
    { rel: 'prefetch', href: '/assets/x' },
    { rel: 'prefetch', href: '/blog/hello' },
    { rel: 'prefetch', href: '/nowhere' },
  ],
})

export default function Page() {
  return <p>HOME</p>
}
