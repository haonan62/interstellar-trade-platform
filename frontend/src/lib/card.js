// A colony card introduces a colony to an administrator on another server.
export const cardOf = (c) => ({ id: c.id, name: c.name, public_key: c.public_key, fingerprint: c.fingerprint })

// parseCard returns { card } or { error }. The server checks that the
// fingerprint matches the key; only a person can check that it is genuine.
export function parseCard(text) {
  if (!text.trim()) return {}
  let c
  try {
    c = JSON.parse(text)
  } catch {
    return { error: 'This is not a complete colony card.' }
  }
  const fields = ['id', 'name', 'public_key', 'fingerprint']
  if (!c || fields.some((f) => typeof c[f] !== 'string' || !c[f])) return { error: 'This is not a complete colony card.' }
  return { card: cardOf(c) }
}

// Name of a peer that may not be hosted on this server.
export const peerName = (colony, peerId, colonies) =>
  colonies?.find((c) => c.id === peerId)?.name ?? colony?.peer_names?.[peerId] ?? peerId.slice(0, 10)
