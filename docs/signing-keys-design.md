# Making signatures mean something (design, partly implemented)

Status: step 1 is implemented (2026-12-27). Steps 2 and 3 are proposals and depend on the decisions at the end.

## Problem

Every message is signed, but the signatures prove less than they seem to:

| Today | Effect |
|---|---|
| Signing keys were stored in plain text (fixed in step 1) | A leaked backup was enough to sign as any colony or user. |
| The server creates and holds every user's key | A user's signature only proves that the server signed. A super_admin can accept a trade as any buyer. |
| A key can never be replaced | After a leak, a colony has to be abandoned. |

## 1. Encrypted keys (done)

Signing keys are encrypted with a master key from the environment (`KEY_ENCRYPTION_KEY`, AES-256-GCM) and opened only to sign. Each is bound to its colony or user, so copying one to another row does not work. The server refuses to start if it cannot open all of them. Existing keys are encrypted at the first start; the master key can be changed. See the runbook.

It protects copies of the data. It does not protect against someone who controls the running server, because the server has the master key. TOTP secrets are still in plain text.

## 2. Users sign in their own browser (proposal)

- The browser creates the key (WebCrypto Ed25519, not extractable, kept in IndexedDB). The server only gets the public key.
- **A key belongs to a device, not to a user.** A user registers one per browser, with password and MFA, and can revoke it. Nothing has to be backed up: after losing a device, register another.
- The user signs an offer, acceptance or cancel request before sending it. The server checks the signature against the user's registered keys and forwards it. The user's colony still vouches for the key by signing the envelope, so other colonies need no change in trust.
- **The signed text travels with the message.** Today the receiver rebuilds the JSON and checks the signature against that, which only works while both sides encode JSON identically; Go and JavaScript do not. New signatures cover a text that starts with its purpose (`itp/offer/v2`), and the receiver reads the values from that text. Old messages keep their rules.
- Automatic actions (rejections, settlements, refunds, expiry) are signed by the colony only, as today.

What it proves: a user's device approved exactly these terms. A dishonest server operator could still register a key of their own for a user or serve altered web code, so it is evidence against outsiders and other administrators, not against the operator.

## 3. Replacing a key (proposal)

- User keys: covered by step 2 (register, revoke).
- Colony keys: an administrator creates the next key. The colony announces it to its peers in a message signed with both keys. The old key stays valid for messages created before the change, so nothing in transit is lost.
- After a leak the old key must not count as proof. The colony then sends its new card another way, and peers compare the fingerprint, as when trust was set up.

## Steps, one pull request each

1. **Encrypted keys (done).**
2. **Signed text.** The new signature format, checked on import, still signed by the server. No visible change.
3. **Device keys.** Registration, signing in the browser, and the end of signing by the server for users who have a device key.
4. **Colony key replacement.**

## Decisions needed

| # | Question | Recommendation | Alternative |
|---|---|---|---|
| 1 | Where does a user's key live? | One per device, never leaves it. | One per user, stored on the server encrypted with a passphrase. Works on any device, but a forgotten passphrase loses the key, and the server sees what it needs to try guesses. |
| 2 | May a super_admin still offer, accept or cancel for a user? | No, once the user has a device key. Withdrawing an offer stays possible, signed by the colony. | Keep it, marked as signed by an administrator. Easier support, weaker evidence. |
| 3 | What about scripts that use the API? | They register a key like a device and sign themselves; the repository gets a small example. | Let the server keep signing for accounts marked as automated. |
| 4 | How do peers accept a colony's new key? | An administrator confirms it in each peer, also when it is signed with the old key. A stolen key then cannot take over a colony. | Accept it automatically when signed with the old key. No work for peers, but a thief can lock the colony out. |
