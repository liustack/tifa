import useSWR, { SWRConfig } from 'swr'
import { Virtuoso } from 'react-virtuoso'
import { page, type PageData } from './route.gen'

type Event = PageData['events'][number]

export const head = () => ({ meta: [{ title: 'Feed · Library pages' }] })

// The browser would fetch the feed again. On the server swr takes it from the fallback the page
// hands it, the data of Load.
const fetchFeed = (url: string): Promise<Event[]> => fetch(url).then((r) => r.json())

// swr's code assigns to array patterns with holes, as in [, a] = b. react-virtuoso sets a timer
// while it renders, which never fires on the server, and renders the first initialItemCount rows.
function Feed() {
  const { data: events = [] } = useSWR('/feed/events', fetchFeed, { revalidateOnMount: false })
  const [, second] = events
  return (
    <section>
      <p className="latest">
        Latest after {events[0]?.order}: {second?.who} {second?.what} {second?.order}
      </p>
      <Virtuoso
        style={{ height: 480 }}
        data={events}
        initialItemCount={20}
        itemContent={(_, e) => (
          <article className="event">
            <b>{e.who}</b> {e.what} {e.order}
          </article>
        )}
      />
    </section>
  )
}

export default function FeedPage() {
  const { events } = page.useLoaderData()
  return (
    <main>
      <h1>Activity</h1>
      <SWRConfig value={{ fallback: { '/feed/events': events } }}>
        <Feed />
      </SWRConfig>
    </main>
  )
}
