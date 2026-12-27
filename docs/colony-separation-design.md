# Separating the colonies (design, partly implemented)

Status: steps 1 and 2 are implemented; the rest is a proposal (2026-12-27). The four decisions at the end need an answer before step 3 starts.

## Problem

The product promises that colonies share nothing except signed bundles. In the code, both colonies read and write the same rows, so information travels faster than the bundles do, and several safety properties only hold because of that.

| Shared today | Where | Effect |
|---|---|---|
| One trade record for both sides | `trades` table, `AppState.Trades` | Accepting, cancelling or expiring on one side is visible on the other at once. A seller's cancel instantly blocks the buyer. |
| One user table (fixed in step 2) | `importOffer`, `importAcceptance`, `importCancel` | The receiving colony looked up the sender's public key itself; the bundle did not carry it. |
| Peer's trust list and key (fixed in step 2) | `requireMutualTrust`, `TrustPeer` | A colony read its peer's settings directly. |
| Peer's books (fixed in step 1) | `importAcceptance` wrote `source.NetObligations` | The seller colony edited the buyer colony's accounts. |
| Force refund | `applyRefund` | It is safe today only because the shared status stops the seller colony from crediting afterwards. With separate records, the same action would create money. |

## Target

Each colony owns its users, accounts, trades, ledger and queues. A request or an import loads and changes **one** colony. Everything known about a peer arrived in a signed message or was entered by an administrator.

**Definition of done:** two servers with separate databases complete, refund and cancel trades by exchanging bundle files only, and the random-operations test passes with bundles lost, repeated and reordered.

## Trade records

Each side has its own record, keyed by `(colony_id, trade_id)`.

```
Seller side                                 Buyer side
offered -> credited                         received -> accepted -> settled
        -> refund_decided                                        -> refunded
        -> withdrawn | expired              received -> withdrawn | expired
withdrawn | expired -> refund_decided
```

- **The seller colony still decides** whether a payment was credited or refunded. The buyer colony never refunds because of a timeout. This is the existing rule.
- `accepted` means the buyer is debited and the money is in the **buyer colony's** escrow until a settlement or a refund arrives.
- Cancelling an offer adds a message, `offer_withdrawn`. If the buyer accepted before it arrived, the acceptance reaches a withdrawn offer and the seller colony answers with a refund, as it does now.
- The check that a closed offer has a recorded debit (`trade.AcceptanceEnvelopeID == ""`) goes away. It reads the shared record; the signed acceptance is the evidence instead.
- A message about an unknown trade is held for an administrator and retried, instead of failing the whole bundle. Bundles can arrive out of order.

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

The obligation is recorded at the settlement import, by the buyer colony itself. Between two colonies, claims minus obligations equals the settlements still in transit. The integrity check reports this per colony, and the platform-wide total remains only where one server hosts every colony.

## Messages

- An offer carries the seller's public key. The seller colony's signature vouches for it, so the buyer colony needs no access to foreign users. Acceptances and cancel requests carry the buyer's key in the same way.
- Trust is set up by exchanging a "colony card" (ID, name, public key, fingerprint). An administrator compares the fingerprint over another channel.
- Each colony checks only its own trust list. This is sufficient: the seller colony trusted the peer when it made the offer, and if it has revoked since, the acceptance is refunded and the refund is still accepted. Trust revocation is what makes this work. The one gap is an offer from before trust was checked at all: accepting it debits the buyer, and the seller colony must trust the peer before it can import the acceptance.
- **Delivery (last step):** messages get a sequence number per route, and every bundle says how far the sender has received the other direction. Unconfirmed messages are exported again automatically, which replaces noticing a loss by hand.
- New fields are optional and omitted when empty, so signatures on existing messages remain valid.

## Migration

One transaction, while both sides are still in one database. The integrity check must pass before and after.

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
2. **Self-contained messages (done).** Carry public keys; set up trust with colony cards. A server can already verify and accept an offer from a colony it does not host. The full trade across servers needs steps 3 and 4.
3. **Separate trade records.** The two state machines, `offer_withdrawn`, held messages, the migration and the new force refund. This is the largest and riskiest step.
4. **Enforce it.** Handlers receive one colony instead of the whole state; add the two-server test. Imports then lock one colony instead of two.
5. **Confirmed delivery.** Sequence numbers and automatic re-export.

Not included: keys held outside the server, colony key rotation, clearing debts between colonies, and tracking delivery of the asset itself.

## Decisions needed

| # | Question | Recommendation | Alternative |
|---|---|---|---|
| 1 | Does each colony get its own server? | Support both: one server may host several colonies, but the code treats them as strangers. | Require one server per colony: cleaner, but more work to run and to demo. |
| 2 | What does a force refund do when the seller colony may have credited the payment? | Treat it as new money: count it as a mint against the colony's cap and keep the escrow open. If a refund arrives later, cancel it against that mint. | Remove force refunds. No risk of extra money, but a payment to a dead colony is lost for good. |
| 3 | What happens to an acceptance signed in time that arrives after the offer expired? | Credit it, up to a settle-by date in the offer (default 30 days), otherwise refund it. Light delay should not void a timely acceptance. | Always refund after expiry. Simpler, but distant colonies could rarely trade. |
| 4 | How does a seller find a buyer in another colony? | Type an address, `username@colony`. The buyer's colony answers an unknown name with a rejection. | Colonies publish user directories to each other. Easier to use, but exposes every username. |

One limit remains in all variants: the acceptance time is stated by the buyer's colony, so a dishonest colony could backdate it. The settle-by date limits the damage; trust between colonies covers the rest.
