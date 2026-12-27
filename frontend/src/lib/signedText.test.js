import { describe, expect, it } from 'vitest'
import { checkDraft, parseSignedText, sha256Hex, signText, toBase64 } from './signedText'

const text = 'itp/cancel/v2\ntrade_id=trd_1\nseller_colony_id=a=b\nbuyer_user_id='

describe('signed texts', () => {
  it('reads values', () => expect(parseSignedText(text, 'itp/cancel/v2')).toEqual({ trade_id: 'trd_1', seller_colony_id: 'a=b', buyer_user_id: '' }))

  it.each([
    ['another purpose', text, 'itp/offer/v2', {}],
    ['another value', text, 'itp/cancel/v2', { trade_id: 'trd_2' }],
    ['a missing value', text, 'itp/cancel/v2', { price: 1 }],
    ['a value given twice', `${text}\ntrade_id=trd_2`, 'itp/cancel/v2', {}],
    ['a line without a name', `${text}\n`, 'itp/cancel/v2', {}],
  ])('refuses %s', (_, t, purpose, expected) => expect(() => checkDraft(t, purpose, expected)).toThrow(/Nothing was signed/))

  it('hashes and signs the UTF-8 bytes', async () => {
    expect(await sha256Hex('Ü')).toBe('913d7314efae6e928bc40f303f3860e56c842124ee6430b1e9d84bec8397e146')
    const pair = await crypto.subtle.generateKey('Ed25519', false, ['sign', 'verify'])
    const signed = await signText({ privateKey: pair.privateKey, publicKey: 'k' }, 'asset=Ü')
    const raw = Uint8Array.from(atob(signed.signature), (c) => c.charCodeAt(0))
    expect(toBase64(raw)).toBe(signed.signature)
    expect(await crypto.subtle.verify('Ed25519', pair.publicKey, raw, new TextEncoder().encode('asset=Ü'))).toBe(true)
  })
})
