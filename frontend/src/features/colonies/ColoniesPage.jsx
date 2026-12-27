import { useState } from 'react'
import { Alert, Box, Button, Card, LinearProgress, Stack, Tooltip, Typography } from '@mui/material'
import { GridActionsCellItem } from '@mui/x-data-grid'
import AddOutlined from '@mui/icons-material/AddOutlined'
import PublicOutlined from '@mui/icons-material/PublicOutlined'
import HandshakeOutlined from '@mui/icons-material/HandshakeOutlined'
import BadgeOutlined from '@mui/icons-material/BadgeOutlined'
import LinkOffOutlined from '@mui/icons-material/LinkOffOutlined'
import TuneOutlined from '@mui/icons-material/TuneOutlined'
import KeyOutlined from '@mui/icons-material/KeyOutlined'
import AccountBalanceOutlined from '@mui/icons-material/AccountBalanceOutlined'
import ReceiptLongOutlined from '@mui/icons-material/ReceiptLongOutlined'
import { useColonies } from '../../api/queries'
import { useSession } from '../../auth/SessionProvider'
import { canManageColony, isSuperAdmin } from '../../auth/permissions'
import PageHeader from '../../components/PageHeader'
import DataTable from '../../components/DataTable'
import Mono from '../../components/Mono'
import { SoftChip } from '../../components/Chips'
import { QueryError } from '../../components/QueryState'
import { formatAmount, formatDateTime } from '../../lib/format'
import { peerName } from '../../lib/card'
import { STATEMENT, maxLoss, peerCredit } from '../../lib/credit'
import { ColonyCardDialog, ConfirmPeerKeyDialog, CreateColonyDialog, CreditLimitDialog, PaymentsDialog, PolicyDialog, ReplaceKeyDialog, RevokeTrustDialog, TrustPeerDialog } from './ColonyDialogs'

function MintUsage({ colony }) {
  const cap = colony.mint_cap || 0
  const used = colony.minted_total || 0
  const pct = cap ? Math.min(100, (used / cap) * 100) : 0
  return (
    <Tooltip title={`${formatAmount(used)} of ${formatAmount(cap)} minted`}>
      <Box sx={{ width: '100%' }}>
        <Typography variant="caption" color="text.secondary">
          {formatAmount(used)} / {formatAmount(cap)}
        </Typography>
        <LinearProgress variant="determinate" value={pct} color={pct > 90 ? 'warning' : 'primary'} sx={{ height: 4, borderRadius: 2 }} />
      </Box>
    </Tooltip>
  )
}

// What each peer owes, against its limit.
function PeerCredit({ colony, colonies }) {
  const peers = peerCredit(colony)
  if (!peers.length)
    return (
      <Typography variant="body2" color="text.secondary">
        None
      </Typography>
    )
  const bound = maxLoss(colony)
  return (
    <Stack spacing={0.5} sx={{ py: 1, width: '100%' }}>
      {peers.map((p) => (
        <Stack key={p.id} direction="row" spacing={1} sx={{ alignItems: 'center', flexWrap: 'wrap' }}>
          <SoftChip label={peerName(colony, p.id, colonies)} tone={p.trusted ? 'primary' : 'default'} />
          <Typography variant="caption" color="text.secondary">
            {p.position < 0 ? `we owe ${formatAmount(-p.position)}` : `owes ${formatAmount(p.position)}`}
            {p.trusted && p.limit !== null && ` · limit ${formatAmount(p.limit)}`}
            {!p.trusted && ' · not trusted'}
          </Typography>
          {p.trusted && p.limit === null && <SoftChip label="No limit" tone="warning" />}
          {p.trusted && p.limit !== null && p.position >= p.limit && <SoftChip label={p.limit === 0 ? 'No credit' : 'Limit reached'} tone="warning" />}
          {colony.statements?.[p.id]?.result === 'differs' && <SoftChip label={STATEMENT.differs.label} tone={STATEMENT.differs.tone} />}
        </Stack>
      ))}
      <Typography variant="caption" color="text.secondary">
        {bound === null ? 'Possible loss is not bounded' : `Possible loss: up to ${formatAmount(bound)}`}
      </Typography>
    </Stack>
  )
}

// Users of one colony see only the card of another.
const Private = () => (
  <Typography variant="body2" color="text.secondary">
    Private
  </Typography>
)

export default function ColoniesPage() {
  const { user } = useSession()
  const colonies = useColonies()
  const [creating, setCreating] = useState(false)
  const [trusting, setTrusting] = useState(null)
  const [showingCard, setShowingCard] = useState(null)
  const [revoking, setRevoking] = useState(null)
  const [editingPolicy, setEditingPolicy] = useState(null)
  const [editingCredit, setEditingCredit] = useState(null)
  const [settlingId, setSettlingId] = useState(null) // the open dialog shows new statements
  const [replacingKey, setReplacingKey] = useState(null)
  const [confirmingKey, setConfirmingKey] = useState(null) // { colony, card }

  const managed = (colonies.data ?? []).filter((c) => canManageColony(user, c.id))
  const settling = managed.find((c) => c.id === settlingId)
  const announced = managed.flatMap((colony) => (colony.announced_keys ?? []).map((card) => ({ colony, card })))

  const columns = [
    {
      field: 'name',
      headerName: 'Colony',
      flex: 1,
      minWidth: 180,
      renderCell: ({ row }) => (
        <Stack sx={{ py: 1 }}>
          <strong>{row.name}</strong>
          <Mono value={row.id} copy />
        </Stack>
      ),
    },
    {
      field: 'trusted_colonies',
      headerName: 'Peers and credit',
      flex: 1.8,
      minWidth: 230,
      sortable: false,
      renderCell: ({ row }) => (row.card_only ? <Private /> : <PeerCredit colony={row} colonies={colonies.data} />),
    },
    { field: 'minted_total', headerName: 'Mint usage', width: 180, renderCell: ({ row }) => (row.card_only ? <Private /> : <MintUsage colony={row} />) },
    {
      field: 'require_dual_control',
      headerName: 'Dual control',
      width: 120,
      renderCell: ({ row, value }) =>
        row.card_only ? <Private /> : <SoftChip label={value ? 'Required' : 'Off'} tone={value ? 'success' : 'default'} />,
    },
    { field: 'created_at', headerName: 'Created', width: 170, valueFormatter: (v) => formatDateTime(v) },
    {
      field: 'actions',
      type: 'actions',
      width: 60,
      getActions: ({ row }) =>
        [
          <GridActionsCellItem key="c" icon={<BadgeOutlined />} label="Show colony card" onClick={() => setShowingCard(row)} showInMenu />,
          canManageColony(user, row.id) && (
            <GridActionsCellItem key="t" icon={<HandshakeOutlined />} label="Trust a peer colony" onClick={() => setTrusting(row)} showInMenu />
          ),
          canManageColony(user, row.id) && Object.keys(row.trusted_colonies ?? {}).some((p) => p !== row.id) && (
            <GridActionsCellItem key="l" icon={<AccountBalanceOutlined />} label="Credit limits" onClick={() => setEditingCredit(row)} showInMenu />
          ),
          canManageColony(user, row.id) && peerCredit(row).length > 0 && (
            <GridActionsCellItem key="b" icon={<ReceiptLongOutlined />} label="Payments and statements" onClick={() => setSettlingId(row.id)} showInMenu />
          ),
          canManageColony(user, row.id) && Object.keys(row.trusted_colonies ?? {}).some((p) => p !== row.id) && (
            <GridActionsCellItem key="r" icon={<LinkOffOutlined />} label="Revoke trust" onClick={() => setRevoking(row)} showInMenu />
          ),
          canManageColony(user, row.id) && (
            <GridActionsCellItem key="k" icon={<KeyOutlined />} label="Signing key" onClick={() => setReplacingKey(row)} showInMenu />
          ),
          isSuperAdmin(user) && (
            <GridActionsCellItem key="p" icon={<TuneOutlined />} label="Supply policy" onClick={() => setEditingPolicy(row)} showInMenu />
          ),
        ].filter(Boolean),
    },
  ]

  return (
    <>
      <PageHeader
        title="Colonies"
        description="Each colony keeps its own keys, ledger and accounts. Two colonies can trade once each trusts the other."
        actions={
          isSuperAdmin(user) && (
            <Button variant="contained" startIcon={<AddOutlined />} onClick={() => setCreating(true)}>
              New colony
            </Button>
          )
        }
      />
      <QueryError error={colonies.error} onRetry={colonies.refetch} />
      {announced.map(({ colony, card }) => (
        <Alert
          key={`${colony.id}/${card.id}`}
          severity="warning"
          sx={{ mb: 2 }}
          action={
            <Button color="inherit" size="small" onClick={() => setConfirmingKey({ colony, card })}>
              Review
            </Button>
          }
        >
          {card.name} announced a new signing key to {colony.name}.
        </Alert>
      ))}
      {managed
        .filter((c) => c.old_key_peers?.length)
        .map((c) => (
          <Alert key={c.id} severity="info" sx={{ mb: 2 }}>
            {c.name} has a new signing key. Not confirmed yet by: {c.old_key_peers.map((p) => peerName(c, p, colonies.data)).join(', ')}.
          </Alert>
        ))}
      <Card>
        <DataTable
          rows={colonies.data}
          columns={columns}
          loading={colonies.isLoading}
          getRowHeight={() => 'auto'}
          initialSort={[{ field: 'name', sort: 'asc' }]}
          empty={{
            icon: PublicOutlined,
            title: 'No colonies yet',
            description: isSuperAdmin(user) ? 'Create the first colony to start onboarding users.' : 'A super administrator has not created any colonies yet.',
          }}
        />
      </Card>
      {creating && <CreateColonyDialog open onClose={() => setCreating(false)} />}
      {trusting && <TrustPeerDialog colony={trusting} onClose={() => setTrusting(null)} />}
      {showingCard && <ColonyCardDialog colony={showingCard} onClose={() => setShowingCard(null)} />}
      {revoking && <RevokeTrustDialog colony={revoking} onClose={() => setRevoking(null)} />}
      {replacingKey && <ReplaceKeyDialog colony={replacingKey} onClose={() => setReplacingKey(null)} />}
      {confirmingKey && <ConfirmPeerKeyDialog {...confirmingKey} onClose={() => setConfirmingKey(null)} />}
      {editingCredit && <CreditLimitDialog colony={editingCredit} onClose={() => setEditingCredit(null)} />}
      {settling && <PaymentsDialog colony={settling} onClose={() => setSettlingId(null)} />}
      {editingPolicy && <PolicyDialog colony={editingPolicy} onClose={() => setEditingPolicy(null)} />}
    </>
  )
}
