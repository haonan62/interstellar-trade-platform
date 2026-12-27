// Credit between colonies. A peer's position is what it owes this colony after
// offsetting debts and payments; negative when this colony owes the peer. A limit of
// null means that none was set yet.
export function peerCredit(colony) {
  const peers = new Set([...Object.keys(colony.trusted_colonies ?? {}), ...Object.keys(colony.positions ?? {})])
  peers.delete(colony.id)
  return [...peers].map((id) => ({
    id,
    trusted: !!colony.trusted_colonies?.[id],
    position: colony.positions?.[id] ?? 0,
    limit: colony.credit_limits?.[id] ?? null,
  }))
}

// maxLoss is the most that peers could end up owing: null without a bound.
export function maxLoss(colony) {
  let sum = 0
  for (const p of peerCredit(colony)) {
    if (p.trusted && p.limit === null) return null
    sum += Math.max(0, p.position, p.trusted ? p.limit : 0)
  }
  return sum
}

// What the peer's latest statement says about both colonies' records.
export const STATEMENT = {
  agrees: { label: 'Records agree', tone: 'success', text: 'Both colonies have the same records.' },
  incomplete: {
    label: 'Not up to date',
    tone: 'default',
    text: 'The records are not the same yet. Messages are still on their way, or more has happened since the statement.',
  },
  differs: {
    label: 'Records differ',
    tone: 'error',
    text: 'The records contradict each other. Compare them with the administrators of the other colony.',
  },
}

// statementRows pairs what both sides have recorded about the same things.
export function statementRows(s) {
  return [
    ['Our sales', s.ours.claims, s.obligations],
    ['Their sales', s.ours.obligations, s.claims],
    ['Their payments', s.ours.received, s.made],
    ['Our payments', s.ours.made, s.received],
  ].map(([label, ours, theirs]) => ({ label, ours, theirs, same: ours.count === theirs.count && ours.sum === theirs.sum }))
}

// parseLimit reads what a person typed: a whole number from 0, or null.
export const parseLimit = (text) => (/^\d{1,15}$/.test(text.trim()) ? Number(text) : null)
