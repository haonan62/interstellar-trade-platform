import { toBase64 } from './signedText'

// This browser's signing keys, one per user, in IndexedDB. The private key is
// not extractable: scripts on this page can use it, but nobody can copy it.

const STORE = 'keys'

function withStore(mode, fn) {
  return new Promise((resolve, reject) => {
    const open = indexedDB.open('itp-device-keys', 1)
    open.onupgradeneeded = () => open.result.createObjectStore(STORE)
    open.onerror = () => reject(open.error)
    open.onsuccess = () => {
      const db = open.result
      const tx = db.transaction(STORE, mode)
      const req = fn(tx.objectStore(STORE))
      tx.oncomplete = () => {
        db.close()
        resolve(req.result)
      }
      tx.onerror = tx.onabort = () => {
        db.close()
        reject(tx.error)
      }
    }
  })
}

// loadDeviceKey returns { privateKey, publicKey } or null.
export const loadDeviceKey = async (userId) => (await withStore('readonly', (s) => s.get(userId))) ?? null

export async function createDeviceKey(userId) {
  if (!globalThis.crypto?.subtle) throw new Error('Signing needs a secure connection: open this site over HTTPS.')
  let pair
  try {
    pair = await crypto.subtle.generateKey('Ed25519', false, ['sign', 'verify'])
  } catch {
    throw new Error('This browser cannot create a signing key. Update it, or use another one.')
  }
  const key = { privateKey: pair.privateKey, publicKey: toBase64(await crypto.subtle.exportKey('raw', pair.publicKey)) }
  await withStore('readwrite', (s) => s.put(key, userId))
  // Read it back: some private windows do not keep keys.
  const stored = await loadDeviceKey(userId)
  if (stored?.publicKey !== key.publicKey) throw new Error('This browser does not keep signing keys. A private window may be the reason.')
  return stored
}
