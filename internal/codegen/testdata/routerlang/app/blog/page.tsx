import { useRouter } from '@tanstack/react-router'

// The links of the head are written as if the site had one language.
export const head = () => ({
  links: [
    { rel: 'alternate', type: 'application/rss+xml', href: '/blog/feed.xml' },
    { rel: 'alternate', type: 'application/rss+xml', title: 'one', href: '/blog/items/7?x=1#top' },
    { rel: 'prefetch', href: '/blog' },
    { rel: 'icon', href: '/store/logo.svg' },
    { rel: 'stylesheet', href: '/assets/site.css' },
    { rel: 'prefetch', href: '/status' },
    { rel: 'me', href: 'https://example.com/blog/feed.xml' },
    { rel: 'preconnect', href: '//cdn.example.com/blog/feed.xml' },
    { rel: 'prefetch', href: '#top' },
    { rel: 'prefetch', href: '?page=2' },
    { rel: 'alternate', hreflang: 'zh-CN', href: '/blog' },
  ],
  meta: [{ name: 'feed', content: '/blog/feed.xml' }],
})

// The URLs of paths that are no Link: a head link to a feed, and a link to a Go route.
export default function Page() {
  const router = useRouter()
  const url = (to: string) => router.buildLocation({ to }).publicHref
  return (
    <main>
      <p>PAGE_BLOG</p>
      <a data-feed href={url('/blog/feed.xml')}>feed</a>
      <a data-item href={url('/blog/items/7')}>item</a>
      <a data-status href={url('/status')}>status</a>
    </main>
  )
}
