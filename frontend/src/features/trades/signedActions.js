import { api } from '../../api/endpoints'
import { loadDeviceKey } from '../../lib/deviceKey'
import { checkDraft, sha256Hex, signText } from '../../lib/signedText'

// For a user with a device key, each action is: get the text, check that it says
// what the user sees, sign it here, and send it. For anyone else the server signs.

async function sign(user, text) {
  const key = await loadDeviceKey(user.id)
  if (!key) throw new Error('This browser has no signing key for you. Add it under Security, or use a browser that has one.')
  return { signed: await signText(key, text) }
}

const seconds = (from, to) => (Date.parse(to) - Date.parse(from)) / 1000

// What an offer must say about the thing sold: goods from stock, or a description.
export const itemTerms = ({ goods, asset }) =>
  goods
    ? ['itp/offer/v3', { asset_origin: goods.origin_colony_id, asset_code: goods.code, asset_name: goods.name, asset_unit: goods.unit, quantity: goods.quantity }]
    : ['itp/offer/v2', { asset }]

// goods: what the user chose from their stock, or undefined for an unlisted item.
// peers: names of the colonies the seller's colony trusts, by ID.
export async function createOffer(user, body, peers, goods) {
  if (!user.signs_on_device || body.seller_user_id !== user.id) return api.createOffer(body)
  const at = body.buyer_address.lastIndexOf('@')
  const colony = body.buyer_address.slice(at + 1).trim()
  const { text } = await api.draftOffer(body)
  const [purpose, item] = itemTerms({ goods, asset: body.asset })
  const values = checkDraft(text, purpose, {
    ...item,
    price: body.price,
    seller_user_id: user.id,
    seller_colony_id: user.colony_id,
    buyer_user_id: '',
    buyer_username: body.buyer_address.slice(0, at).trim().toLowerCase(),
  })
  if (colony !== values.buyer_colony_id && colony.toLowerCase() !== peers[values.buyer_colony_id]?.toLowerCase()) {
    throw new Error('The text to sign names another colony. Nothing was signed.')
  }
  if (
    (body.ttl_seconds && seconds(values.created_at, values.expires_at) !== body.ttl_seconds) ||
    (body.settle_within_seconds && seconds(values.expires_at, values.settle_by) !== body.settle_within_seconds)
  ) {
    throw new Error('The text to sign has other time limits. Nothing was signed.')
  }
  return api.createOffer(await sign(user, text))
}

export async function acceptTrade(user, trade) {
  if (!user.signs_on_device) return api.acceptTrade(trade.id)
  // The acceptance names the seller's text by its hash, so check that text too.
  const { signed_offer: offer } = await api.trade(trade.id, trade.colony_id)
  if (offer) {
    const [purpose, item] = itemTerms(trade)
    checkDraft(offer.text, purpose, { ...item, trade_id: trade.id, price: trade.price, seller_colony_id: trade.seller_colony_id })
  }
  const { text } = await api.draftAcceptance(trade.id)
  checkDraft(text, 'itp/acceptance/v2', {
    trade_id: trade.id,
    offer_sha256: offer ? await sha256Hex(offer.text) : '',
    price: trade.price,
    seller_colony_id: trade.seller_colony_id,
    buyer_user_id: user.id,
    buyer_colony_id: trade.buyer_colony_id,
  })
  return api.acceptTrade(trade.id, await sign(user, text))
}

export async function requestCancel(user, trade) {
  if (!user.signs_on_device || trade.buyer_user_id !== user.id) return api.cancelTrade(trade.id, trade.colony_id)
  const { text } = await api.draftCancel(trade.id, trade.colony_id)
  checkDraft(text, 'itp/cancel/v2', { trade_id: trade.id, seller_colony_id: trade.seller_colony_id, buyer_user_id: user.id, buyer_colony_id: trade.buyer_colony_id })
  return api.cancelTrade(trade.id, trade.colony_id, await sign(user, text))
}
