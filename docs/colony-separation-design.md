# Separating the colonies

Status: all five steps are implemented (2026-12-27). The four decisions at the end were made on 2026-12-27.

## Problem

The product promises that colonies share nothing except signed bundles. In the code, both colonies read and write the same rows, so information travels faster than the bundles do, and several safety properties only hold because of that.

| Shared today | Where | Effect |
|---|---|---|
| One trade record for both sides (fixed in step 3) | `trades` table, `AppState.Trades` | Accepting, cancelling or expiring on one side is visible on the other at once. A seller's cancel instantly blocks the buyer. |
| One user table (fixed in step 2) | `importOffer`, `importAcceptance`, `importCancel` | The receiving colony looked up the sender's public key itself; the bundle did not carry it. |
| Peer's trust list and key (fixed in step 2) | `requireMutualTrust`, `TrustPeer` | A colony read its peer's settings directly. |
| Peer's books (fixed in step 1) | `importAcceptance` wrote `source.NetObligations` | The seller colony edited the buyer colony's accounts. |
| Force refund (fixed in step 3) | `applyRefund` | It was safe only because the shared status stopped the seller colony from crediting afterwards. With separate records, the same action would have created money unnoticed. |

## Target

Each colony owns its users, accounts, trades, ledger and queues. A request or an import loads and changes **one** colony. Everything known about a peer arrived in a signed message or was entered by an administrator.

**Definition of done:** two servers with separate databases complete, refund and cancel trades by exchanging bundle files only, and the random-operations test passes with bundles lost, repeated and reordered.

## Trade records

Each side has its own record, keyed by `(colony_id, trade_id)`.

```
Seller side                                      Buyer side
offered -> credited                              received -> accepted -> settled
        -> refund_decided                                             -> refunded
        -> withdrawn | expired | rejected        received -> withdrawn | expired
expired -> credited                              rejected
withdrawn | expired | rejected -> refund_decided
```

- **The seller colony still decides** whether a payment was credited or refunded. The buyer colony never refunds because of a timeout. This is the existing rule.
- `accepted` means the buyer is debited and the money is in the **buyer colony's** escrow until a settlement or a refund arrives.
- Withdrawing an offer sends `offer_withdrawn`. If the buyer accepted before it arrived, the acceptance reaches a withdrawn offer and the seller colony answers with a refund.
- An offer for someone who is not an active user of the buyer colony is answered with `offer_rejected`; both sides keep a `rejected` record.
- A signed acceptance or cancel request is the evidence that the buyer was debited. The seller colony always answers it by crediting or refunding, whatever state the offer is in.
- An acceptance signed before the offer expired is credited even if it arrives later, until the settle-by date in the offer.
- **Held messages:** a verified message that cannot be applied (unknown trade, a settlement for a payment that was never made, or invalid content) is held and does not fail the bundle. It is retried when another message about that trade is applied, or by an administrator, who can also discard it. A colony holds at most 500; beyond that, imports that would add one fail.

## Money

Each colony can check its own books without seeing any other:

```
balances + own escrow = minted + claims on peers - obligations to peers
```

| Event | Seller colony | Buyer colony |
|---|---|---|
| Accept | | balance -P, escrow +P |
| Acceptance imported, credited | balance +P, claim +P | |
| Settlement imported | | escrow -P, obligation +P |
| Refund imported | | escrow -P, balance +P |
| Force refund approved | | balance +P, minted +P (escrow unchanged) |
| Refund imported after a force refund | | escrow -P, minted -P |

The obligation is recorded at the settlement import, by the buyer colony itself. Between two colonies, claims minus obligations equals the settlements still in transit. The integrity check reports this per colony, and a platform-wide total: balances + escrow = minted + what colonies on other servers owe, where escrow leaves out payments already credited by a seller colony on this server.

## Messages

- An offer carries the seller's public key. The seller colony's signature vouches for it, so the buyer colony needs no access to foreign users. Acceptances and cancel requests carry the buyer's key in the same way.
- Trust is set up by exchanging a "colony card" (ID, name, public key, fingerprint). An administrator compares the fingerprint over another channel.
- Each colony checks only its own trust list. This is sufficient: the seller colony trusted the peer when it made the offer, and if it has revoked since, the acceptance is refunded and the refund is still accepted. Trust revocation is what makes this work. The one gap is an offer from before trust was checked at all: accepting it debits the buyer, and the seller colony must trust the peer before it can import the acceptance.
- **Delivery:** see below.
- New fields are optional and omitted when empty, so signatures on existing messages remain valid.

## Confirmed delivery

- A message stays in the outbox, and is part of every export, until the peer confirms it.
- Each bundle carries a signed **receipt**: the IDs of the latest messages (up to 1000) that arrived from that peer. Every bundle repeats them, so it does not matter which bundles are lost. If more arrived, the rest are sent again and confirmed next time. Receipts are not confirmed themselves.
- If a bundle is lost, export again; exports are not stored. Confirmed messages are, once each: a colony restored from a backup has lost what it confirmed since, and its peer can download them again (`GET /relay/bundles`).
- Held messages count as arrived. An offer refused because trust was revoked does not: it is offered again until it expires or is withdrawn.
- A message made obsolete leaves the outbox early: an expired offer, and an acceptance that the buyer asks to cancel. The cancel request also proves the debit, so the seller colony answers it with a refund, or ignores it if it already credited the payment.
- An export too large for one bundle continues with the next one and then starts over.

**Why IDs and not sequence numbers**, as first planned: a colony restored from a backup would hand out old numbers again, and the peer's "received up to 10" would confirm messages it never saw. IDs also need no numbering of messages from before the upgrade.

What it does not do:
- Bundles still travel by hand. Nothing is sent until someone exports, and the Relay page shows what is unconfirmed and since when.
- Messages for a colony that never answers stay in the outbox.
- Messages exported before the upgrade are not tracked. Their bundles can still be downloaded (`GET /relay/bundles`).
- **Upgrade both colonies before exchanging bundles.** An older version refuses a bundle with a receipt, and never confirms anything.

## Migration

PostgreSQL migration 004, and `books_version` 2 for the state file. One transaction, while both sides are still in one database. Fields that only the other side knew are dropped from each record, a side without a colony on this server gets no record, and an unknown status aborts the upgrade.

| Shared status | Seller record | Buyer record |
|---|---|---|
| `offer_pending_export` | offered | none |
| `offer_received` | offered | received |
| `acceptance_pending_export` | offered | accepted |
| `settlement_pending_export` | credited | accepted (obligations were already corrected in step 1) |
| `completed` | credited | settled |
| `refund_pending_export` | refund_decided | accepted |
| `refunded` | refund_decided | refunded |
| `cancelled`, `expired` | withdrawn, expired | same, if the offer had been imported |

A force-refunded trade needs care: its acceptance may still be waiting for export. Marking the seller record `refund_decided` prevents a later credit.

## Steps, one pull request each

1. **Local books (done).** Record the obligation at settlement import; check the per-colony equation in the integrity check and the random-operations test.
2. **Self-contained messages (done).** Carry public keys; set up trust with colony cards. A server can already verify and accept an offer from a colony it does not host.
3. **Separate trade records (done).** The two state machines, `offer_withdrawn` and `offer_rejected`, held messages, settle-by dates, `username@colony`, the migration and the new force refund.
4. **Enforce it (done).** Every operation that acts for a colony gets a state holding only that colony (`storage.Scope.Colony`, `service/colony.go`), on both stores. Looking for another colony's data finds nothing, and writing it fails. Imports lock one colony. The random-operations test and the main trade flows also run with each colony on a server and database of its own.
5. **Confirmed delivery (done).** Receipts and automatic re-export. After random losses, the random-operations test delivers a few bundles in each direction and requires that every message is confirmed and no payment is left in escrow.

What still spans colonies on one server, on purpose:
- Logins: usernames are unique per server, and a super_admin acts for every colony on it.
- Finding out which colony a request is about (a trade or approval ID, or a buyer or peer named by its ID on this server). These lookups run before the operation and are listed in `service/colony.go`.
- Listings and the integrity check for a super_admin. Everyone else sees their own colony, and only the card of the others.

Not included: keys held outside the server, colony key rotation, clearing debts between colonies, and tracking delivery of the asset itself.

## Decisions (made 2026-12-27)

| # | Question | Decision | Alternative rejected |
|---|---|---|---|
| 1 | Does each colony get its own server? | Support both: one server may host several colonies, but the code treats them as strangers. | Require one server per colony: cleaner, but more work to run and to demo. |
| 2 | What does a force refund do when the seller colony may have credited the payment? | It is new money: it counts as a mint against the colony's cap and the escrow stays open. If a refund arrives later, it cancels that mint. | Remove force refunds. No risk of extra money, but a payment to a dead colony is lost for good. |
| 3 | What happens to an acceptance signed in time that arrives after the offer expired? | Credit it, up to a settle-by date in the offer (default 30 days), otherwise refund it. Light delay should not void a timely acceptance. | Always refund after expiry. Simpler, but distant colonies could rarely trade. |
| 4 | How does a seller find a buyer in another colony? | Type an address, `username@colony`. The buyer's colony answers an unknown name with a rejection. | Colonies publish user directories to each other. Easier to use, but exposes every username. |

One limit remains in all variants: the acceptance time is stated by the buyer's colony, so a dishonest colony could backdate it. The settle-by date limits the damage; trust between colonies covers the rest.

An address reveals one thing: a trusted colony can test whether a username exists, because unknown names are rejected.
