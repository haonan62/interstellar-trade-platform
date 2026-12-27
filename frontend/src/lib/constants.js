// Values mirror backend/internal/domain (trade_state.go, model.go).

export const ROLES = ['super_admin', 'colony_admin', 'trader', 'relay_operator']

export const ROLE_META = {
  super_admin: { label: 'Super admin', color: 'warning', description: 'Full platform control' },
  colony_admin: { label: 'Colony admin', color: 'primary', description: 'Manages one colony' },
  trader: { label: 'Trader', color: 'success', description: 'Creates and accepts offers' },
  relay_operator: { label: 'Relay operator', color: 'info', description: 'Moves bundles between colonies' },
}

// Every colony keeps its own record of a trade; trade.side says whose it is.
// tone: MUI palette key used by StatusChip. step: position in TRADE_STEPS.
export const TRADE_STATUS = {
  // seller colony
  offered: { label: 'Offered', tone: 'info', step: 0 },
  credited: { label: 'Paid to seller', tone: 'success', step: 1 },
  refund_decided: { label: 'Refund sent', tone: 'default' },
  // buyer colony
  received: { label: 'Awaiting acceptance', tone: 'warning', step: 0 },
  accepted: { label: 'Accepted · in escrow', tone: 'info', step: 1 },
  settled: { label: 'Settled', tone: 'success', step: 2 },
  refunded: { label: 'Refunded', tone: 'default' },
  // either
  withdrawn: { label: 'Withdrawn', tone: 'error' },
  expired: { label: 'Expired', tone: 'default' },
  rejected: { label: 'Rejected', tone: 'error' },
}

export const TRADE_STEPS = {
  seller: ['Offer sent', 'Payment received'],
  buyer: ['Offer received', 'Accepted, payment in escrow', 'Settled'],
}

export const OPEN_TRADE_STATUSES = new Set(['offered', 'received', 'accepted'])
export const COMPLETED_TRADE_STATUSES = new Set(['credited', 'settled'])

export const tradeKey = (t) => `${t.colony_id}/${t.id}`

export const APPROVAL_TYPE = {
  mint: 'Mint funds',
  force_refund: 'Force refund',
  policy: 'Policy change',
  credit_limit: 'Credit limit',
  payment: 'Payment by a peer',
  stock_add: 'Add stock',
  stock_remove: 'Remove stock',
  stock_assign: 'Assign goods',
}

export const APPROVAL_STATUS = {
  pending: { label: 'Pending', tone: 'warning' },
  approved: { label: 'Approved', tone: 'success' },
  rejected: { label: 'Rejected', tone: 'error' },
}
