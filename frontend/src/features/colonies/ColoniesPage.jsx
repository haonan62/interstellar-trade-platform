import { useState } from 'react'
import { Box, Button, Card, LinearProgress, Stack, Tooltip, Typography } from '@mui/material'
import { GridActionsCellItem } from '@mui/x-data-grid'
import AddOutlined from '@mui/icons-material/AddOutlined'
import PublicOutlined from '@mui/icons-material/PublicOutlined'
import HandshakeOutlined from '@mui/icons-material/HandshakeOutlined'
import BadgeOutlined from '@mui/icons-material/BadgeOutlined'
import LinkOffOutlined from '@mui/icons-material/LinkOffOutlined'
import TuneOutlined from '@mui/icons-material/TuneOutlined'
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
import { ColonyCardDialog, CreateColonyDialog, PolicyDialog, RevokeTrustDialog, TrustPeerDialog } from './ColonyDialogs'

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
      headerName: 'Trusted peers',
      flex: 1.3,
      minWidth: 200,
      sortable: false,
      renderCell: ({ row, value }) => {
        if (row.card_only) return <Private />
        const peers = Object.keys(value ?? {})
        return peers.length ? (
          <Stack direction="row" spacing={0.5} sx={{ flexWrap: 'wrap', rowGap: 0.5, py: 1 }}>
            {peers.map((p) => (
              <SoftChip key={p} label={peerName(row, p, colonies.data)} tone="primary" />
            ))}
          </Stack>
        ) : (
          <Typography variant="body2" color="text.secondary">
            None
          </Typography>
        )
      },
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
            <GridActionsCellItem key="r" icon={<LinkOffOutlined />} label="Revoke trust" onClick={() => setRevoking(row)} showInMenu />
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
      {editingPolicy && <PolicyDialog colony={editingPolicy} onClose={() => setEditingPolicy(null)} />}
    </>
  )
}
