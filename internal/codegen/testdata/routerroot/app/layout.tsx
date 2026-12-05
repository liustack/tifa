import { Outlet } from '@tanstack/react-router'

export const documentHead = {
  links: [{ rel: 'alternate', type: 'application/atom+xml', href: '/rss.xml' }],
}

export default function App() {
  return (
    <div>
      <nav>APP_NAV</nav>
      <Outlet />
    </div>
  )
}
