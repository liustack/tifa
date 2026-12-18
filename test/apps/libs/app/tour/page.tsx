import { useRef } from 'react'
import gsap from 'gsap'
import { useGSAP } from '@gsap/react'
import { page } from './route.gen'

export const head = () => ({ meta: [{ title: 'Tour · Library pages' }] })

// registerPlugin wakes the ticker of gsap, which takes setTimeout when there is no
// requestAnimationFrame. On the server the timer never fires, and the steps render without the
// styles the animation sets in the browser.
gsap.registerPlugin(useGSAP)

export default function TourPage() {
  const { steps } = page.useLoaderData()
  const scope = useRef<HTMLOListElement>(null)
  useGSAP(() => gsap.from('.step', { opacity: 0, y: 24, stagger: 0.08 }), { scope })
  return (
    <main>
      <h1>Product tour</h1>
      <ol ref={scope}>
        {steps.map((s, i) => (
          <li key={i} className="step">
            <h2>{s.title}</h2>
            <p>{s.text}</p>
          </li>
        ))}
      </ol>
    </main>
  )
}
