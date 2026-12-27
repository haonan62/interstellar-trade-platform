import { formatAmount } from './format'

// The largest quantity one change may have, see domain.MaxAmount.
export const MAX_QUANTITY = 1_000_000_000_000

export const formatQuantity = (n, unit) => (unit ? `${formatAmount(n)} ${unit}` : formatAmount(n))

// parseQuantity reads what a person typed: a whole number from 1, or null.
export function parseQuantity(text) {
  const t = text.trim()
  const n = /^\d{1,13}$/.test(t) ? Number(t) : 0
  return n >= 1 && n <= MAX_QUANTITY ? n : null
}

// Goods with the same code but different origins are different goods.
export const assetKey = (a) => `${a.origin_colony_id}/${a.code}`

export const validCode = (code) => /^[A-Z0-9][A-Z0-9-]{0,15}$/i.test(code.trim())

// heldBy returns how much of an asset a user holds in a colony.
export const heldBy = (holdings, colonyId, userId, key) =>
  holdings.find((h) => h.colony_id === colonyId && h.user_id === userId && assetKey(h) === key)?.quantity ?? 0

// describeItem says what a trade sells. An unlisted item can have any text, also
// one that looks like goods from stock, so it is always marked.
export const describeItem = (t) =>
  t.goods
    ? `${formatQuantity(t.goods.quantity, t.goods.unit)} of ${t.goods.name} (${t.goods.code})`
    : `“${t.asset}” (unlisted item)`
