import { describe, expect, it } from 'vitest'
import { parseCard, peerName } from './card'

const card = { id: 'col_1', name: 'Mars', public_key: 'k', fingerprint: 'ab-cd' }

describe('colony cards', () => {
  it('reads a card and drops unknown fields', () => {
    expect(parseCard(JSON.stringify({ ...card, extra: 1 }))).toEqual({ card })
  })
  it('keeps the request to confirm a replaced key', () => {
    expect(parseCard(JSON.stringify({ ...card, confirm_key: true }))).toEqual({ card: { ...card, confirm_key: true } })
  })
  it('rejects incomplete input', () => {
    expect(parseCard('')).toEqual({})
    for (const bad of ['{"id":', 'null', '[]', JSON.stringify({ ...card, fingerprint: '' })]) expect(parseCard(bad).error).toBeTruthy()
  })
  it('names peers from the server, then the card, then the id', () => {
    expect(peerName({ peer_names: { a: 'Old' } }, 'a', [{ id: 'a', name: 'New' }])).toBe('New')
    expect(peerName({ peer_names: { a: 'Old' } }, 'a', [])).toBe('Old')
    expect(peerName({}, 'col_1234567890', [])).toBe('col_123456')
  })
})
