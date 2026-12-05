import { useRouter } from '@tanstack/react-router'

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
