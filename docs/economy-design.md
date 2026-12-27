# A real economy: credit limits, netting and assets (implemented)

Status: all four steps are implemented. The six decisions at the end were made on 2026-12-27.

## Problem

Trades settle correctly, but what they settle in has little meaning:

| Today | Effect |
|---|---|
| When Earth credits a seller, it creates Earth money against a claim on Mars. Nothing limited that claim (`NetClaims`) before step 1. | Mars can mint as much as it likes and buy everything Earth sells. Earth's sellers hold money backed by a promise that nobody has to keep. |
| Claims and obligations only ever grow. | Two colonies that trade evenly look deeply in debt to each other, and a debt can never be paid. |
| Each colony keeps its own totals and never compares them. | Two servers can disagree about a debt without anyone noticing. |
| An asset is a line of text. | A seller can sell what they do not have, or sell it twice, and a buyer receives nothing they could sell on. |

## Target

- A colony never credits more against a peer than its administrators allowed.
- Mutual debts offset each other, both sides can check that they agree, and the rest can be paid.
- A seller can sell only what they hold. Payment and goods change hands together, or not at all.

These rules stay: a request or import changes **one** colony; the seller's colony decides every trade; signed bundles are the only way information travels.

## 1. Position and credit limit (done)

A colony's **position** with a peer is what the peer owes it, after offsetting:

```
position = claims - obligations - payments received + payments made
```


A negative position means the colony owes the peer. The **credit limit** is the highest position that the colony's administrators allow for that peer.

Example: the limit for Mars is 1,000. Mars has bought for 900 and sold for 300, so the position is 600 and Mars can buy for another 400. If Mars sells more to Earth, it can buy more. Balanced trade is therefore never blocked.

**Where it is checked**

| Moment | Colony | Check |
|---|---|---|
| Acceptance arrives | seller's | **Decides.** If position + price is above the limit, the trade is refunded with the reason "credit limit reached". This goes in `importAcceptance`, next to the check for revoked trust. |
| Offer is created | seller's | Refused if this offer alone would exceed the limit now. This only spares people a pointless round trip. |
| Buyer accepts | buyer's | A warning, if the peer has shared its limit. It may be out of date. |

The import locks the colony, so two acceptances cannot both use the last of the limit.

**Rules**
- A limit of 0 means "no credit": the peer can buy only as much as it has sold or paid.
- Lowering the limit below the current position stops new credit and changes no existing trade.
- Trusting a new peer requires a limit. Existing trust links keep trading without one after the upgrade, and the Colonies page marks them until an administrator sets it.
- Raising a limit needs a second administrator where the colony requires dual control. Lowering it does not, so that an administrator can react quickly. A limit can be raised but not removed.
- Under dual control a new peer starts at 0 until its first limit is approved. Revoking trust keeps the limit, so trusting the peer again is no way around the approval.
- A proposal lapses if the limit changes before it is approved: it may have been lowered for a reason that the proposer did not know.
- Revoking trust is still the way to stop everything.

What it does not do: it limits a loss, it does not prevent one. A peer can use its full limit and never pay. The most a colony can lose this way is the sum of its limits, or of the debts where they are higher already. The page shows that sum.

Refund reasons are plain text, so peers on an older version need no change for this step.

## 2. Netting, statements and payments

### Netting is a rule, not a message

Mutual debts always offset, because every check and screen uses the position. The gross totals remain as lifetime counters.

The alternative is a protocol in which both colonies agree to cancel 300 on each side. It needs a proposal, an answer and reserved amounts while messages cross, and in the end the position is the same as before. It would add risk and change nothing.

### Statements: do we agree?

A colony sends a `statement` with its lifetime totals for the peer and its credit limit. The totals are the number and sum of trades it credited, trades settled with it, payments it received and payments it made. Because it covers both directions, each side sees a disagreement as soon as the other one has sent a statement. The peer compares it with its own records:

| Result | Meaning |
|---|---|
| Same count, same sum | They agree. |
| The debtor has fewer trades or payments | Messages are still on their way or held. Not a dispute. |
| Same count, other sum | They disagree: shown to the administrators. |
| The debtor states more than the creditor recorded | They disagree. The debtor only learns of these from the creditor, so the creditor has lost records, for example through a restored backup. |
| The debtor has more than the creditor stated | The statement is older than what has arrived since. Not a dispute. |

A statement is sent when an administrator asks for it, with every recorded payment, and when a limit is set or changed, so that buyers can be warned.

A newer statement replaces one that has not been confirmed yet, so at most one per peer waits in the outbox. Statements never change money.

The counts for existing trades come from the trade records at the upgrade.

### Payments: reducing a debt

There is no money above the colonies, so the balance has to be paid with something outside the platform, for example a shipment, or be forgiven. Only the **creditor** can say that this happened, since only it loses the claim:

1. Mars pays outside the platform.
2. An administrator of Earth records it: amount, kind (`paid` or `forgiven`) and a reference. It cannot exceed Earth's current position. A second administrator approves it where dual control is on.
3. Earth's payments received rise at once, and Earth sends a signed `payment_recorded`.
4. Mars applies it automatically: its payments made rise. Nobody at Mars has to agree, because it only reduces what Mars owes.

One message is enough. Payments only add to counters, so it does not matter whether one arrives before or after settlements that are still on their way.

**The money equation does not change.** Balances + escrow = minted + claims - obligations stays as it is, because claims and obligations are not reduced. Payments are separate counters for each peer, and no user's balance changes. Between two colonies, payments received equal payments made plus those in transit. Where both colonies are on one server, the integrity check verifies that the debtor never knows of more trades or payments than the creditor recorded. For colonies on separate servers, the statements do this.

A debtor whose payment is never recorded can only complain: the platform cannot see what happened outside. Mars can keep its own note, and the statement shows that Earth has not recorded it.

**Not included: netting across three or more colonies.** If Earth owes Mars, Mars owes Venus and Venus owes Earth, all three debts could shrink. That needs three colonies to commit together over slow links, where one missing answer blocks the others. Recorded payments can do the same by hand.

## 3. Assets (done)

### What an asset is

A colony keeps **stock**: whole units of an asset type held by a user.

- An asset type has an origin colony, a code, a name and a unit, for example `Earth / ORE`, "Iron ore", kg. Earth's ore and Mars's ore are different types and never mix.
- An administrator adds stock (mined, delivered) and removes it (used, lost). Both are in the ledger, and need a second administrator under dual control, like minting.
- A type cannot be changed or deleted, because stock and signed offers refer to it.
- Stock received in a trade can be sold on. The type keeps its origin.

The origin is a label, not a guarantee. Mars could claim to hold Earth ore that never existed. As with money, a buyer relies on the colony it buys from, and administrators decide which colonies to trust. A guarantee would need the origin colony to confirm every resale, at the speed of light.

### Trading stock

The seller's colony already decides the payment, so it decides the goods in the same step. **No new messages are needed**; the offer gets new fields.

| Event | Seller's colony | Buyer's colony |
|---|---|---|
| Offer created | stock -> locked | |
| Buyer accepts | | balance -> escrow (as today) |
| Acceptance credited | locked -> sent, and the seller is paid | |
| Settlement imported | | goods -> buyer, and escrow -> obligation |
| Refund decided, offer withdrawn or rejected | locked -> stock | escrow -> balance when the refund arrives (as today) |

Each colony changes payment and goods in one transaction. A lost bundle delays the trade; it cannot leave one side with both.

**Expired offers.** An acceptance signed in time is still credited until the settle-by date, 30 days after expiry by default. The goods must stay locked until then, or there would be nothing to deliver. The regular sweep, which closes open offers, also unlocks the goods of expired ones after that date. So that this is not a trap, a seller can release an expired offer early. An acceptance that arrives later is then refunded. This is a new transition, `expired -> withdrawn`.

**Force refunds.** After a force refund, the settlement can still arrive. The buyer has their money back, so giving them the goods too would be wrong. The goods then belong to the colony, which paid for them with new money, and an administrator assigns them (Stock page, `POST /stock/assign`; a second administrator under dual control).

**Types of other colonies.** The buyer's colony adds the type to its books when the buyer accepts, so nothing can stand in the way of the settlement. An offer is rejected, and the goods go back to the seller, if it describes a known type differently (another name or unit), if it claims a type of the buyer's own colony that does not exist, or if the buyer's colony has reached the limit of 1,000 types.

**Books for each asset type**, checked by the integrity check like money:

```
held by users + held by the colony + locked = added - removed + received - sent
```

The totals must also match the ledger, and what is locked, sent and received must match the trade records.

Between two colonies, sent minus received equals the settlements in transit.

### Signed offers

The seller must sign what is sold. `itp/offer/v3` has the fields of v2, and replaces `asset` by origin, code, name, unit and quantity. The price is for the whole lot. An acceptance names the offer by its hash, so it does not change.

- v2 offers stay valid, for trades in progress and for unlisted items (decision 6).
- The browser and [sign-example.mjs](../scripts/sign-example.mjs) check origin, code, unit and quantity before they sign.
- An unlisted item can have any text, also one that looks like goods from stock, so the pages always mark it as unlisted.
- An older peer holds a v3 offer as invalid. **Upgrade both colonies before trading stock.** The held offer can be retried after the upgrade.

## Storage

| New | Where |
|---|---|
| Limit, payments and settlement counts per peer | the colony document, next to `net_claims` |
| Asset types and stock per user | new tables, keyed like `accounts` by colony and user, so that a request loads only the rows it needs |
| Asset fields and locked quantity | the trade record |

The colony document changes with almost every trade, so stock must not go there: it would grow with the number of users.

## Tests

The random-operations test decides whether this works. It gets limit changes, payments, statements, stock and stock trades, with bundles lost, repeated and reordered. After every step:

- no credit was given above the limit at that moment;
- payments made never exceed payments received at the peer;
- the books of every asset type balance, in each colony and across both;
- no quantity is negative, and no unit is sold twice.

After recovery, both statements agree and nothing is locked for a finished trade. Fixed cases: two acceptances for the last of the limit, both colonies at their limit, a payment that overtakes a settlement, an early release that crosses an acceptance, and a settlement after a force refund.

## Steps, one pull request each

1. **Credit limits (done).** Position, limit, the two checks at the seller's colony, dual control and the Colonies page. No protocol change, and it closes the largest gap.
2. **Statements and payments (done).** Two new messages, the comparison, the new integrity line and the buyer's warning, which needs the shared limit. An older peer holds both messages, so an administrator there has to retry the held payments after its upgrade.
3. **Stock (done).** Asset types, adding and removing, the books and a Stock page. With a state file, going back to an older version drops the stock; PostgreSQL keeps it.
4. **Trading stock (done).** `itp/offer/v3`, locking, delivery with the settlement, early release and the force-refund rule. Do not go back to an older version once goods have been offered: it does not know them and would credit or refund a trade without moving them.

Steps 1 and 2 are useful without 3 and 4, and the other way round.

## Decisions (made 2026-12-27)

| # | Question | Decision | Alternative rejected |
|---|---|---|---|
| 1 | Does the limit count open offers? | No, only credited trades. An offer can still be refunded if the limit is full by then. | Reserve the price when the offer is made. No surprise refunds, but offers that nobody accepts block the limit for weeks. |
| 2 | Does a colony tell a peer its limit? | Yes, with the statement. The buyer sees a warning before their money is tied up for a round trip. | Keep it private. The peer learns it only from refunds. |
| 3 | How are mutual debts netted? | By rule: every check uses the position. | A message that cancels both sides. A signed agreement on record, but more protocol for the same position. |
| 4 | How is a remaining debt paid? | Outside the platform; the creditor records it. | A shared reserve currency. Debts could be paid in the platform, but someone has to issue it, and all colonies must trust them. |
| 5 | When does the buyer own the goods? | When the settlement arrives, together with the payment. | When the buyer confirms a shipment. Closer to physical trade and good for a map, but it needs another message, a new state and rules for disputes. It can be added later. |
| 6 | Can sellers still offer free text? | Yes, as an "unlisted item" that is clearly marked as not tracked. Services need it. | No, only stock. Stricter, but every trade then needs an asset type first. |
