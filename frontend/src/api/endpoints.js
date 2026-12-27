import { json, request } from './client'

const post = (path, body, headers) => json(path, { method: 'POST', body, headers })
const id = encodeURIComponent

// One function per backend route. Paths mirror backend/internal/httpapi.
export const api = {
  // auth
  needsBootstrap: () => json('/api/v1/bootstrap'),
  bootstrap: (body, bootstrapToken) => post('/api/v1/auth/bootstrap', body, { 'X-Bootstrap-Token': bootstrapToken }),
  login: (body) => post('/api/v1/auth/login', body),
  logout: () => post('/api/v1/auth/logout'),
  me: () => json('/api/v1/auth/me'),
  changePassword: (body) => post('/api/v1/auth/password', body),
  completeReset: (body) => post('/api/v1/auth/reset-password', body),
  enrollMFA: () => post('/api/v1/auth/mfa/enroll'),
  confirmMFA: (code) => post('/api/v1/auth/mfa/confirm', { code }),

  // signing devices
  devices: () => json('/api/v1/auth/devices'),
  registerDevice: (body) => post('/api/v1/auth/devices', body),
  revokeDevice: (deviceId) => post(`/api/v1/auth/devices/${id(deviceId)}/revoke`),

  // overview
  dashboard: () => json('/api/v1/dashboard'),

  // colonies
  colonies: () => json('/api/v1/colonies'),
  createColony: (body) => post('/api/v1/colonies', body),
  // body: { peer_colony_id } for a colony on this server, or { card }; replace_key
  // if the peer is trusted already and has a new key; credit_limit is required for a new link
  trustPeer: (colonyId, body) => post(`/api/v1/colonies/${id(colonyId)}/trust`, body),
  // body: { peer_colony_id, key_stolen? }
  revokeTrust: (colonyId, body) => post(`/api/v1/colonies/${id(colonyId)}/trust/revoke`, body),
  confirmPeerKey: (colonyId, peerColonyId, fingerprint) =>
    post(`/api/v1/colonies/${id(colonyId)}/trust/confirm-key`, { peer_colony_id: peerColonyId, fingerprint }),
  replaceColonyKey: (colonyId, compromised) => post(`/api/v1/colonies/${id(colonyId)}/key/replace`, { compromised }),
  retireOldKey: (colonyId) => post(`/api/v1/colonies/${id(colonyId)}/key/retire-old`),
  // 200 = applied, 202 = proposed (dual control)
  // Answers 200 if applied, 202 if a second administrator must approve.
  setCreditLimit: (colonyId, peerColonyId, creditLimit) =>
    request(`/api/v1/colonies/${id(colonyId)}/credit-limit`, { method: 'POST', body: { peer_colony_id: peerColonyId, credit_limit: creditLimit } }),
  // The creditor records what a peer paid. body: { peer_colony_id, amount, kind, reference }; 200 or 202 as above
  recordPayment: (colonyId, body) => request(`/api/v1/colonies/${id(colonyId)}/payments`, { method: 'POST', body }),
  sendStatement: (colonyId, peerColonyId) => post(`/api/v1/colonies/${id(colonyId)}/statement`, { peer_colony_id: peerColonyId }),
  setPolicy: (colonyId, body) => request(`/api/v1/colonies/${id(colonyId)}/policy`, { method: 'POST', body }),

  // users
  users: () => json('/api/v1/users'),
  createUser: (body) => post('/api/v1/users', body),
  setUserActive: (userId, active) => post(`/api/v1/users/${id(userId)}/active`, { active }),
  setUserRoles: (userId, roles) => post(`/api/v1/users/${id(userId)}/roles`, { roles }),
  issueReset: (userId) => post(`/api/v1/users/${id(userId)}/reset-password`),
  resetMFA: (userId) => post(`/api/v1/users/${id(userId)}/mfa/reset`),

  // accounts
  accounts: () => json('/api/v1/accounts'),
  // 200 = minted, 202 = proposed (dual control)
  mint: (body) => request('/api/v1/accounts/mint', { method: 'POST', body }),

  // stock: { assets, holdings }
  stock: () => json('/api/v1/stock'),
  // body: { code, name, unit }
  defineAsset: (colonyId, body) => post(`/api/v1/colonies/${id(colonyId)}/assets`, body),
  // body: { colony_id, user_id, origin_colony_id, code, quantity, reason }; 200 = changed, 202 = proposed (dual control)
  addStock: (body) => request('/api/v1/stock/add', { method: 'POST', body }),
  assignStock: (body) => request('/api/v1/stock/assign', { method: 'POST', body }),
  removeStock: (body) => request('/api/v1/stock/remove', { method: 'POST', body }),

  // trades
  trades: () => json('/api/v1/trades'),
  // includes what the users signed
  trade: (tradeId, colonyId) => json(`/api/v1/trades/${id(tradeId)}?${new URLSearchParams({ colony_id: colonyId })}`),
  // A draft is the text to sign. The action then takes { signed } as its body.
  draftOffer: (body) => post('/api/v1/trades/offers/draft', body),
  draftAcceptance: (tradeId) => post(`/api/v1/trades/${id(tradeId)}/accept/draft`),
  draftCancel: (tradeId, colonyId) => post(`/api/v1/trades/${id(tradeId)}/cancel/draft?${new URLSearchParams({ colony_id: colonyId })}`),
  createOffer: (body) => post('/api/v1/trades/offers', body),
  acceptTrade: (tradeId, body) => post(`/api/v1/trades/${id(tradeId)}/accept`, body),
  // colonyId: whose record; the seller colony withdraws, the buyer colony asks for a refund
  cancelTrade: (tradeId, colonyId, body) => post(`/api/v1/trades/${id(tradeId)}/cancel?${new URLSearchParams({ colony_id: colonyId })}`, body),
  forceRefund: (tradeId) => post(`/api/v1/trades/${id(tradeId)}/force-refund`),

  // approvals (dual control)
  approvals: () => json('/api/v1/approvals'),
  approve: (actionId) => post(`/api/v1/approvals/${id(actionId)}/approve`),
  reject: (actionId) => post(`/api/v1/approvals/${id(actionId)}/reject`),

  // relay
  // The body is the bundle itself; the header says how many messages did not fit.
  exportBundle: async (body) => {
    const { data, headers } = await request('/api/v1/relay/export', { method: 'POST', body })
    return { bundle: data, remaining: Number(headers.get('X-Outbox-Remaining')) || 0 }
  },
  exportedBundles: (colonyId) => json(`/api/v1/relay/bundles?${new URLSearchParams({ colony_id: colonyId })}`),
  exportedBundle: (bundleId) => json(`/api/v1/relay/bundles/${id(bundleId)}`),
  importBundle: (body) => post('/api/v1/relay/import', body),
  delivery: (colonyId) => json(`/api/v1/colonies/${id(colonyId)}/delivery`),
  heldMessages: (colonyId) => json(`/api/v1/colonies/${id(colonyId)}/held`),
  retryHeld: (colonyId, envelopeId) => post(`/api/v1/colonies/${id(colonyId)}/held/${id(envelopeId)}/retry`),
  discardHeld: (colonyId, envelopeId) => post(`/api/v1/colonies/${id(colonyId)}/held/${id(envelopeId)}/discard`),

  // ledger
  integrity: () => json('/api/v1/integrity'),
  ledger: (colonyId, { limit = 200, beforeSeq } = {}) => {
    const q = new URLSearchParams({ colony_id: colonyId, limit: String(limit) })
    if (beforeSeq) q.set('before_seq', String(beforeSeq))
    return json(`/api/v1/ledger?${q}`)
  },
}
