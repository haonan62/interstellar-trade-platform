import { describe, expect, it } from 'vitest'
import { describeItem, heldBy, MAX_QUANTITY, parseQuantity, validCode } from './stock'

describe('stock', () => {
  it('reads whole quantities only', () => {
    expect(parseQuantity(' 12 ')).toBe(12)
    expect(parseQuantity(String(MAX_QUANTITY))).toBe(MAX_QUANTITY)
    for (const bad of ['', '0', '-1', '1.5', '1e3', 'ten', String(MAX_QUANTITY + 1)]) expect(parseQuantity(bad)).toBeNull()
  })

  it('checks codes like the server', () => {
    for (const ok of ['ORE', 'ore', 'H2O', 'FE-56', 'A'.repeat(16)]) expect(validCode(ok)).toBe(true)
    for (const bad of ['', '-A', 'A/B', 'A B', 'A'.repeat(17)]) expect(validCode(bad)).toBe(false)
  })

  it('marks unlisted items, whatever they are called', () => {
    const goods = { quantity: 1200, unit: 'kg', name: 'Iron ore', code: 'ORE' }
    expect(describeItem({ asset: 'x', goods })).toMatch(/^1.?200 kg of Iron ore \(ORE\)$/)
    expect(describeItem({ asset: '1200 kg Iron ore (ORE)' })).toContain('unlisted item')
  })

  it('keeps goods of different origins apart', () => {
    const h = [
      { colony_id: 'm', user_id: 'u', origin_colony_id: 'e', code: 'ORE', quantity: 7 },
      { colony_id: 'm', user_id: 'u', origin_colony_id: 'm', code: 'ORE', quantity: 3 },
    ]
    expect(heldBy(h, 'm', 'u', 'm/ORE')).toBe(3)
    expect(heldBy(h, 'm', 'x', 'm/ORE')).toBe(0)
  })
})
