import { describe, expect, it } from 'vitest'
import { tradeActions } from './tradeActions'

const seller = { id: 's', colony_id: 'earth', roles: ['trader'] }
const buyer = { id: 'b', colony_id: 'mars', roles: ['trader'] }
const marsAdmin = { id: 'a', colony_id: 'mars', roles: ['colony_admin'] }
const root = { id: 'r', roles: ['super_admin'] }
const record = (side, status, extra) => ({ side, status, colony_id: side === 'seller' ? 'earth' : 'mars', seller_user_id: 's', buyer_user_id: 'b', ...extra })
const allowed = (user, t) => Object.entries(tradeActions(user, t)).filter(([, v]) => v).map(([k]) => k)

describe('tradeActions', () => {
  it.each([
    ['seller withdraws an open offer', seller, record('seller', 'offered'), ['withdraw']],
    ['buyer accepts', buyer, record('buyer', 'received'), ['accept']],
    ['buyer asks for a refund', buyer, record('buyer', 'accepted'), ['requestRefund']],
    ['buyer colony admin may force a refund', marsAdmin, record('buyer', 'accepted'), ['forceRefund']],
    ['only once', marsAdmin, record('buyer', 'accepted', { force_refunded_at: 'x' }), []],
    ['super admin on the seller record', root, record('seller', 'offered'), ['withdraw']],
    ['super admin on the buyer record', root, record('buyer', 'accepted'), ['requestRefund', 'forceRefund']],
    ['nothing once credited', seller, record('seller', 'credited'), []],
    ['seller releases the goods of an expired offer', seller, record('seller', 'expired', { goods_locked: true }), ['release']],
    ['nothing if they are released', seller, record('seller', 'expired', { goods: {} }), []],
    ['nothing on an expired offer', buyer, record('buyer', 'expired'), []],
  ])('%s', (_, user, trade, want) => expect(allowed(user, trade)).toEqual(want))

  it('super admin cannot sign for a buyer with a device', () =>
    expect(tradeActions(root, record('buyer', 'accepted'), { signs_on_device: true })).toMatchObject({ requestRefund: false, forceRefund: true }))
})
