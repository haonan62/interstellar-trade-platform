// Texts that a user signs; see docs/signing-keys-design.md. The server drafts
// them. Before signing, the page checks that a draft says what the user asked for.

const utf8 = (s) => new TextEncoder().encode(s)

export function parseSignedText(text, purpose) {
  const [first, ...lines] = text.split('\n')
  if (first !== purpose) throw new Error('The server sent a text for another purpose. Nothing was signed.')
  const values = {}
  for (const line of lines) {
    const at = line.indexOf('=')
    const name = line.slice(0, at)
    if (at < 1 || Object.hasOwn(values, name)) throw new Error('The server sent an invalid text. Nothing was signed.')
    values[name] = line.slice(at + 1)
  }
  return values
}

// checkDraft throws unless the text has this purpose and these values.
export function checkDraft(text, purpose, expected) {
  const values = parseSignedText(text, purpose)
  for (const [name, want] of Object.entries(expected)) {
    if (values[name] !== String(want)) {
      throw new Error(`The text to sign does not match your request (${name}: ${values[name] ?? 'missing'}). Nothing was signed.`)
    }
  }
  return values
}

export async function sha256Hex(text) {
  const sum = new Uint8Array(await crypto.subtle.digest('SHA-256', utf8(text)))
  return Array.from(sum, (b) => b.toString(16).padStart(2, '0')).join('')
}

export const toBase64 = (buffer) => btoa(String.fromCharCode(...new Uint8Array(buffer)))

// signText returns what the server and the other colony check.
export async function signText({ privateKey, publicKey }, text) {
  return { text, signature: toBase64(await crypto.subtle.sign('Ed25519', privateKey, utf8(text))), public_key: publicKey }
}
