#!/usr/bin/env node
// Example of a script that trades with its own signing key (Node 20 or later).
//
//   export ITP_URL=http://localhost:8080 ITP_USER=alice ITP_PASSWORD=... ITP_KEY=alice.key
//   node scripts/sign-example.mjs register "Trading bot"     # once
//   node scripts/sign-example.mjs offer bob@Mars ore 100
//   node scripts/sign-example.mjs accept trd_... ore 100     # what you expect to buy, and the price
//   node scripts/sign-example.mjs cancel trd_...
//
// "ore" is an unlisted item, a mere description. Goods from stock are written as
// ORIGIN_COLONY_ID/CODE:QUANTITY UNIT, for example "col_1/ORE:500 kg".
//
// ITP_TOTP is needed if the account uses two-factor authentication. Signing in
// and registering each use up a code, so set ITP_TOKEN (a session token) as well
// to register with a fresh one.
//
// The key file is the private key: whoever has it and the password can trade as
// this user. After "register", the server no longer signs for the user.
// The texts are described in docs/signing-keys-design.md.

import { createHash, createPrivateKey, createPublicKey, generateKeyPairSync, sign } from 'node:crypto'
import { existsSync, readFileSync, writeFileSync } from 'node:fs'

const { ITP_URL = 'http://localhost:8080', ITP_USER, ITP_PASSWORD, ITP_TOTP, ITP_KEY = 'itp.key' } = process.env
let token = process.env.ITP_TOKEN

async function post(path, body, method = 'POST') {
  const res = await fetch(`${ITP_URL}/api/v1${path}`, {
    method,
    headers: { 'Content-Type': 'application/json', ...(token && { Authorization: `Bearer ${token}` }) },
    body: body && JSON.stringify(body),
  })
  const data = await res.json()
  if (!res.ok) throw new Error(`${path}: ${data.message}`)
  return data
}
const get = (path) => post(path, undefined, 'GET')

function signText(text) {
  if (!existsSync(ITP_KEY)) throw new Error(`no key at ${ITP_KEY}; run register first`)
  const key = createPrivateKey(readFileSync(ITP_KEY))
  const publicKey = Buffer.from(createPublicKey(key).export({ format: 'jwk' }).x, 'base64url').toString('base64')
  return { text, signature: sign(null, Buffer.from(text), key).toString('base64'), public_key: publicKey }
}

// Never sign a text without checking what it says.
function check(text, purpose, expected) {
  const [first, ...lines] = text.split('\n')
  const values = Object.fromEntries(lines.map((l) => [l.slice(0, l.indexOf('=')), l.slice(l.indexOf('=') + 1)]))
  if (first !== purpose || Object.keys(values).length !== lines.length) throw new Error(`not a valid ${purpose}:\n${text}`)
  for (const [name, want] of Object.entries(expected)) {
    if (values[name] !== String(want)) throw new Error(`${name} is not ${want}:\n${text}`)
  }
}

// What the offer must say about the thing sold.
function item(asset) {
  const goods = asset.match(/^([^/]+)\/([A-Z0-9-]+):([1-9]\d*) (.+)$/)
  if (!goods) return { request: { asset }, purpose: 'itp/offer/v2', terms: { asset } }
  const [, origin, code, quantity, unit] = goods
  return {
    request: { goods: { origin_colony_id: origin, code, quantity: Number(quantity) } },
    purpose: 'itp/offer/v3',
    terms: { asset_origin: origin, asset_code: code, asset_unit: unit, quantity },
  }
}

const actions = {
  async register(me, name) {
    // "wx": never overwrite a key.
    if (!existsSync(ITP_KEY)) writeFileSync(ITP_KEY, generateKeyPairSync('ed25519').privateKey.export({ type: 'pkcs8', format: 'pem' }), { mode: 0o600, flag: 'wx' })
    const signed = signText(`itp/device/v1\nuser_id=${me.id}\nname=${name}`)
    return post('/auth/devices', { name, password: ITP_PASSWORD, totp_code: ITP_TOTP, signed })
  },

  async offer(me, buyer, asset, price) {
    const { request, purpose, terms } = item(asset)
    const { text } = await post('/trades/offers/draft', { seller_user_id: me.id, buyer_address: buyer, ...request, price: Number(price) })
    check(text, purpose, { ...terms, seller_user_id: me.id, buyer_username: buyer.slice(0, buyer.lastIndexOf('@')).toLowerCase(), price })
    return post('/trades/offers', { signed: signText(text) })
  },

  async accept(me, id, asset, price) {
    const { signed_offer: offer } = await get(`/trades/${id}?colony_id=${me.colony_id}`)
    if (!offer) throw new Error('this offer is from before signed texts; accept it in the web page')
    const { purpose, terms } = item(asset)
    check(offer.text, purpose, { ...terms, trade_id: id, price })
    const { text } = await post(`/trades/${id}/accept/draft`)
    check(text, 'itp/acceptance/v2', { trade_id: id, offer_sha256: createHash('sha256').update(offer.text).digest('hex'), price, buyer_user_id: me.id })
    return post(`/trades/${id}/accept`, { signed: signText(text) })
  },

  async cancel(me, id) {
    const { text } = await post(`/trades/${id}/cancel/draft`)
    check(text, 'itp/cancel/v2', { trade_id: id, buyer_user_id: me.id })
    return post(`/trades/${id}/cancel`, { signed: signText(text) })
  },
}

const [action, ...args] = process.argv.slice(2)
if (!Object.hasOwn(actions, action ?? '') || args.length !== actions[action].length - 1) {
  console.error('usage: sign-example.mjs register NAME | offer USER@COLONY ASSET PRICE | accept TRADE ASSET PRICE | cancel TRADE')
  process.exit(2)
}
try {
  token ??= (await post('/auth/login', { username: ITP_USER, password: ITP_PASSWORD, totp_code: ITP_TOTP })).token
  console.log(JSON.stringify(await actions[action](await get('/auth/me'), ...args), null, 2))
} catch (err) {
  console.error(err.message)
  process.exit(1)
}
