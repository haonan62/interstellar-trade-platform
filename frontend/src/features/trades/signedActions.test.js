import { describe, expect, it } from 'vitest'
import { checkDraft } from '../../lib/signedText'
import { itemTerms } from './signedActions'

describe('the item in an offer', () => {
  const goods = { origin_colony_id: 'col_e', code: 'ORE', name: 'Iron ore', unit: 'kg', quantity: 500 }
  const text = 'itp/offer/v3\ntrade_id=t\nasset_origin=col_e\nasset_code=ORE\nasset_name=Iron ore\nasset_unit=kg\nquantity=500'
  const check = (trade, t = text) => () => checkDraft(t, ...itemTerms(trade))

  it('matches goods exactly', () => {
    expect(check({ goods })).not.toThrow()
    for (const other of [{ quantity: 50 }, { unit: 't' }, { name: 'Gold' }, { origin_colony_id: 'col_m' }, { code: 'ICE' }]) {
      expect(check({ goods: { ...goods, ...other } })).toThrow(/Nothing was signed/)
    }
  })

  it('never takes an unlisted item for goods', () => {
    expect(check({ goods }, 'itp/offer/v2\nasset=500 kg Iron ore (ORE)')).toThrow(/another purpose/)
    expect(check({ asset: 'x' })).toThrow(/another purpose/)
  })
})
