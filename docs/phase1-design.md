# Phase 1 — Core correctness (design + status)

## Done (no wire-format / data-model change)

| Item | Decision | Alternative rejected |
|---|---|---|
| Atomic updates | `StoreUpdate` runs the handler on a deep copy (JSON round-trip) and swaps it in only after the copy is durably written. Any handler error or persist error leaves memory and disk untouched. | Hand-ordering "validate then apply" in every handler: fragile, one miss reintroduces the bug. Kept as defence in depth (e.g. `importAcceptance` computes all checked sums before mutating). |
| State machine | `backend/internal/domain/trade_state.go`: one transition table per side (seller colony, buyer colony); all status changes go through `AdvanceTrade`. | Ad-hoc string comparisons. |
| Idempotency | Per trade and step: a message for a step the trade already passed is a no-op counted in `skipped_duplicates`; a message arriving before its predecessor state is held (see separate trade records below). | Rejecting duplicates with an error: poisons the whole (atomic) bundle. |
| Import validation | Payload colony IDs must equal envelope source/target; users must belong to the stated colony; an offer for an existing trade must match its fields; settlement payload must match seller user/colony. | — |
| Arithmetic | `addChecked`, `MaxAmount` (1e12) for prices and each mint. | — |
| Ledger conservation | Property test, random loss/duplication/reordering, invariant checked every step: minted = balances + escrow. | — |

Risks / limits
- Copy-on-write is O(state) per write. Acceptable for the POC; Phase 3 replaces it.

## Implemented after approval (additive wire-format / data-model changes)

Status: A and B are IMPLEMENTED and tested; C is an accepted non-goal.

Compatibility notes
- All new JSON fields are `omitempty` or additive; the offer signable keeps `expires_at` `omitempty`, so signatures of pre-expiry offers stay byte-identical (tested).
- `POST /accounts/mint` is unchanged for colonies without dual control; with dual control it returns 202 and a pending action.
- New endpoints: `POST /trades/{id}/cancel`, `POST /trades/{id}/force-refund`, `POST /colonies/{id}/policy`, `GET /approvals`, `POST /approvals/{id}/approve|reject`.
- New envelope types `cancel_request` (buyer to seller colony) and `refund` (seller colony to buyer colony). A peer running old code rejects them as unsupported types (ASSUMED: not tested against an old build).
- A force refund adds money to the system if the seller colony really credited; hence always dual-controlled and documented as requiring out-of-band confirmation.
- Time: expiry uses the buyer-attested, signed acceptance time, so light delay does not make a timely acceptance late; it does trust the buyer colony's clock (Phase 2 replaces wall-clock ordering).

## Protocol fixes (2026-12-27)

- **Lost bundles**: a message is exported again until the other colony confirms it, so the next export repairs a loss; see "Confirmed delivery" in [colony-separation-design.md](colony-separation-design.md). `GET /colonies/{id}/delivery` shows what is unconfirmed. `GET /relay/bundles` serves confirmed messages, for a peer restored from a backup, and exports from before the upgrade. Both colonies must be upgraded before they exchange bundles.
- **Bundle size**: an export stops at 4 MiB (half the import limit) and reports what is left in `X-Outbox-Remaining`; messages keep their order. Assets are limited to 200 characters and display names to 100.
- **Trust checks**: each colony checks only its own trust list: the seller's colony when an offer is made, the buyer's when it is accepted, and the receiving one on import. If the seller's colony has revoked trust in the meantime, the acceptance is refunded.
- **Self-contained messages**: offers, acceptances and cancel requests carry the sender's public key, which the sending colony vouches for by signing the envelope. Imports use the message and the key held for the peer, never the peer's own data. Older messages without a key are accepted on the colony's signature alone: that signature is also the only thing that vouches for a key in a newer message.
- **Signed texts**: what a user signs is a readable text that travels with the message, and an acceptance names the offer it accepts by hash; see [signing-keys-design.md](signing-keys-design.md). Assets can no longer contain line breaks or control characters. Both colonies must be upgraded before they exchange bundles.
- **Colony cards** (`POST /colonies/{id}/trust` with `card`): ID, name, public key and fingerprint, for trusting a colony on another server. Administrators must compare the fingerprint over another channel. The key of a trusted peer is replaced only on request (`replace_key`) or by confirming its announcement; see [signing-keys-design.md](signing-keys-design.md).
- **Dual control**: where a colony requires it, only a super_admin can create, promote, reactivate or reset a colony_admin. Where it does not, a force refund needs a super_admin as proposer or approver. Admin accounts created before dual control was switched on are not re-checked: review them when enabling it.

- **Credit limits** (`POST /colonies/{id}/credit-limit`): what a peer may owe the colony after offsetting mutual debts and payments. An acceptance that would exceed it is refunded. `POST /colonies/{id}/trust` needs `credit_limit` for a new link; see [economy-design.md](economy-design.md).
- **Payments and statements** (`POST /colonies/{id}/payments`, `/statement`): debts are paid outside the platform and recorded by the creditor, with a second administrator under dual control. Statements show both colonies whether their records agree. Neither changes a user's balance.
- **Stock** (`POST /colonies/{id}/assets`, `/stock/add`, `/stock/remove`, `GET /stock`): an administrator defines asset types and adds or removes what a user holds, with a reason and, under dual control, a second administrator. Goods in an offer are locked and change hands together with the payment. Both colonies must be upgraded before they trade stock; an older one holds such offers. See [economy-design.md](economy-design.md).
- **Trust revocation** (`POST /colonies/{id}/trust/revoke`): new offers and acceptances stop at once. Trades in progress wind down: an acceptance not yet credited is refunded, settlements and refunds are still imported, and offers in a bundle are skipped without failing it.
- **Separate trade records**: each colony has its own record of a trade and learns the rest from messages; see [colony-separation-design.md](colony-separation-design.md) for the states. In the API, a trade has `colony_id` and `side`, and users see only their own colony's record. A super_admin sees both and must pass `?colony_id=` to `GET /trades/{id}` or `POST /trades/{id}/cancel` when both are possible.
- **One colony per operation**: see step 4 in [colony-separation-design.md](colony-separation-design.md). `GET /users` now lists only the caller's colony, `GET /colonies` shows only the card of other colonies (`card_only`), and dashboard counts cover the caller's colony. A super_admin still sees everything. Exporting to a colony that was never trusted is a 404.
- **New messages**: `offer_withdrawn` and `offer_rejected`. Messages that cannot be applied are held (`GET /colonies/{id}/held`, `POST /colonies/{id}/held/{envelope}/retry|discard`).
- **Buyers by address**: `POST /trades/offers` takes `buyer_address` (`username@colony`, or `username@col_...` if the name is ambiguous). `buyer_user_id` still works for users on the same server.
- **Settle-by date**: `settle_within_seconds` (default 30 days after expiry). Older offers use the default.
- **Force refund**: mints new money for the buyer against the colony's cap and leaves the payment in escrow. A later refund cancels the mint (`mint_cancelled` in the ledger); a later settlement leaves it in place.
- **Local books**: each colony writes only its own claims and obligations, and must satisfy balances + escrow = minted + claims - obligations on its own. A buyer colony now records its obligation when it imports the settlement. `net_obligations` in the API therefore rises later than `net_claims`; the difference is settlements in transit. Upgrades correct payments in transit once (PostgreSQL migration 003, `meta.books_version` in the state file).
- **Integrity check**: ledgers, mint totals, each colony's books of money and stock, and money conservation are re-verified at start-up and on a timer. The chain is not keyed, so this finds corruption and careless edits, not an attacker who rewrites the whole chain.

## Original proposal (kept for reference)

### A. Expiry, cancel, refund (two-generals tradeoff)
Problem: the buyer is debited at acceptance; if the acceptance is lost, funds are stuck in escrow forever. Neither side can know if the other saw the message.
Proposal (safety over liveness):
1. Offer carries `expires_at`; acceptance must be signed before it, and the seller colony rejects acceptances arriving after it **unless** the trade already moved past offer.
2. Seller colony is the single authority for the trade outcome. Buyer may request `cancel_request` only while the acceptance is unacknowledged; refund happens only on a signed `refund` envelope from the seller colony ("seller rejected / expired, you are refunded").
3. Buyer-side timeout never refunds unilaterally (that would allow double-spend if the seller credited just before). Stuck escrow is visible and resolved by an admin dual-control action. Cost: liveness under partitions; benefit: no double credit.
New statuses: `expired`, `cancelled`, `refunded`; new envelope types: `cancel_request`, `refund`; new fields: `expires_at`.

### B. Mint caps and dual control
Needs per-colony `minted_total` + `mint_cap` fields and a `pending_mints` collection (second admin approves). Per-mint limit is already enforced.

### C. Asset / delivery leg
Done for goods from stock, see [economy-design.md](economy-design.md); the original proposal was: documented **non-goal** for now. Trades are payment-for-label only; ownership and delivery need an asset registry and a delivery-confirmation envelope, which is a separate design.

## Verification (run on 2026-10-14)
See the phase report: `go vet`, `go test -race`, golangci-lint v1.64.8 and the demo flow all pass; issue 3 tests still fail by design (Phase 3).

