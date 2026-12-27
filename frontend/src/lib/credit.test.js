import { describe, expect, it } from 'vitest'
import { maxLoss, parseLimit, peerCredit, statementRows } from './credit'

const earth = {
  id: 'earth',
  trusted_colonies: { earth: 'k', mars: 'k', venus: 'k' },
  positions: { mars: 600, luna: 50 },
  credit_limits: { mars: 1000, venus: 0, luna: 900 },
}

describe('credit between colonies', () => {
  it('lists every peer with its position and limit', () => {
    expect(peerCredit(earth)).toEqual([
      { id: 'mars', trusted: true, position: 600, limit: 1000 },
      { id: 'venus', trusted: true, position: 0, limit: 0 },
      { id: 'luna', trusted: false, position: 50, limit: 900 },
    ])
  })
  it('bounds the loss by limits, and by debts that exist already', () => {
    expect(maxLoss(earth)).toBe(1050) // Luna gets no new credit
    expect(maxLoss({ ...earth, credit_limits: { ...earth.credit_limits, mars: 100 } })).toBe(650)
    expect(maxLoss({ ...earth, credit_limits: { mars: 1000 } })).toBeNull()
  })
  it('compares each record with what the other side calls it', () => {
    const t = (count, sum) => ({ count, sum })
    const rows = statementRows({
      claims: t(1, 10), obligations: t(2, 20), received: t(3, 30), made: t(4, 40),
      ours: { claims: t(2, 20), obligations: t(1, 10), received: t(4, 40), made: t(3, 31) },
    })
    expect(rows.map((r) => r.same)).toEqual([true, true, true, false])
  })
  it('reads whole numbers from 0', () => {
    expect(['0', ' 25 '].map(parseLimit)).toEqual([0, 25])
    for (const bad of ['', '-1', '1.5', '1e3', 'x']) expect(parseLimit(bad)).toBeNull()
  })
})
