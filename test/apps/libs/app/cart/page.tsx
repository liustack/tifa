import { useState } from 'react'
import { atom, computed } from 'nanostores'
import { useStore } from '@nanostores/react'
import { Folder, MailPlus } from 'kubai-icons-react'
import { page, type PageData } from './route.gen'

type Line = PageData['lines'][number]

export const head = () => ({ meta: [{ title: 'Cart · Library pages' }] })

const money = (cents: number) => '$' + (cents / 100).toFixed(2)

// A store for each render, made from the data of Load, so no visitor sees another's cart. Reading a
// computed store mounts it, and nanostores sets a timer to unmount it later, which never fires on
// the server.
function useCart(lines: Line[]) {
  const [stores] = useState(() => {
    const items = atom(lines)
    const count = computed(items, (all) => all.reduce((n, l) => n + l.qty, 0))
    const total = computed(items, (all) => all.reduce((n, l) => n + l.qty * l.cents, 0))
    return { items, count, total }
  })
  return { items: useStore(stores.items), count: useStore(stores.count), total: useStore(stores.total) }
}

export default function CartPage() {
  const { lines } = page.useLoaderData()
  const { items, count, total } = useCart(lines)
  // kubai-icons-react takes clearTimeout as the fallback of cancelAnimationFrame when it loads.
  return (
    <main>
      <h1>
        <Folder size={20} /> Cart
      </h1>
      <ul>
        {items.map((l) => (
          <li key={l.sku} className="line">
            {l.qty} × {l.name} {money(l.cents)}
          </li>
        ))}
      </ul>
      <p className="total">
        {count} items, {money(total)}
      </p>
      <button type="button">
        <MailPlus size={16} title="Email the cart" /> Email the cart
      </button>
    </main>
  )
}
