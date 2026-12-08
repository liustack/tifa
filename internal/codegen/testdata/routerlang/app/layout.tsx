import { Outlet } from '@tanstack/react-router'
import { useLanguages } from 'tifa/client'

export default function App() {
  // The language switch: each language of the area, the page itself where it has a version there.
  const languages = useLanguages()
  return (
    <div>
      <nav>APP_NAV</nav>
      <nav>
        {languages.map((l) => (
          <a key={l.language} data-switch={l.language} data-same={String(l.samePage)} href={l.url}>
            {l.language}
          </a>
        ))}
      </nav>
      <Outlet />
    </div>
  )
}
