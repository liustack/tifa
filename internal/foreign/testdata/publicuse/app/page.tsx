export default function Page() {
  return (
    <div>
      <img src="/logo.png" alt="" />
      <link rel="icon" href="/favicon.ico" />
      <link rel="apple-touch-icon" href="/apple-touch-icon-180x180.png" />
      <img src="/missing.png" alt="" />
      <a href="/terms.pdf">Terms</a>
      <a href="/notes.txt">Notes</a>
      <img src="/assets/hashed.png" alt="" />
      <img src="/icons/icon-192.png" alt="" />
      <img src='/photos/cat.JPG?v=2' alt="" />
    </div>
  )
}

// The image of a share card keeps one address: cards shared before still show it.
export const head = () => ({
  meta: [
    { property: 'og:image', content: '/logo.png' },
    {
      name: 'twitter:image',
      content: '/photos/cat.JPG',
    },
  ],
})
