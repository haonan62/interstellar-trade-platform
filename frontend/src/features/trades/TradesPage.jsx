import { useState } from 'react'
import { useSearchParams } from 'react-router-dom'
import { Button, Card, Divider, InputAdornment, Stack, Tab, Tabs, TextField, Tooltip, Typography } from '@mui/material'
import AddOutlined from '@mui/icons-material/AddOutlined'
import SearchOutlined from '@mui/icons-material/SearchOutlined'
import SwapHorizOutlined from '@mui/icons-material/SwapHorizOutlined'
import { GridActionsCellItem } from '@mui/x-data-grid'
import CheckCircleOutline from '@mui/icons-material/CheckCircleOutline'
import BlockOutlined from '@mui/icons-material/BlockOutlined'
import UndoOutlined from '@mui/icons-material/UndoOutlined'
import GavelOutlined from '@mui/icons-material/GavelOutlined'
import LockOpenOutlined from '@mui/icons-material/LockOpenOutlined'
import { api } from '../../api/endpoints'
import { useAction, useTrade, useTrades, useUsers } from '../../api/queries'
import { useSession } from '../../auth/SessionProvider'
import { canTrade, isSuperAdmin } from '../../auth/permissions'
import PageHeader from '../../components/PageHeader'
import DataTable from '../../components/DataTable'
import ConfirmDialog from '../../components/ConfirmDialog'
import { TradeStatusChip } from '../../components/Chips'
import { QueryError } from '../../components/QueryState'
import { useNotify } from '../../components/Notifications'
import { COMPLETED_TRADE_STATUSES, OPEN_TRADE_STATUSES, tradeKey } from '../../lib/constants'
import { formatAmount, formatRelative } from '../../lib/format'
import { describeItem } from '../../lib/stock'
import CreateOfferDialog from './CreateOfferDialog'
import TradeDetailDrawer from './TradeDetailDrawer'
import { acceptTrade, requestCancel } from './signedActions'
import { tradeActions } from './tradeActions'

const FILTERS = {
  all: () => true,
  open: (t) => OPEN_TRADE_STATUSES.has(t.status),
  completed: (t) => COMPLETED_TRADE_STATUSES.has(t.status),
  closed: (t) => !OPEN_TRADE_STATUSES.has(t.status) && !COMPLETED_TRADE_STATUSES.has(t.status),
}

// Confirmation copy for each action. `run` calls the API; `signed` ones are signed
// by the user.
const ACTIONS = {
  accept: {
    title: 'Accept offer',
    message: (t) => `Accept ${describeItem(t)} for ${formatAmount(t.price)} credits? The amount moves into escrow until settlement.${t.goods ? ' You own the goods when the settlement arrives.' : ' No colony keeps track of an unlisted item or checks that it is delivered.'}`,
    label: 'Accept',
    signed: true,
    run: (t, user) => acceptTrade(user, t),
    done: 'Offer accepted. Export a relay bundle to notify the seller colony.',
  },
  withdraw: {
    title: 'Withdraw offer',
    message: (t) =>
      `Withdraw the offer for ${describeItem(t)}? If the buyer accepts before the withdrawal reaches their colony, they are refunded.`,
    label: 'Withdraw',
    danger: true,
    run: (t) => api.cancelTrade(t.id, t.colony_id),
    done: 'Offer withdrawn. Export a relay bundle to tell the buyer colony.',
  },
  release: {
    title: 'Release goods',
    message: (t) =>
      `Put ${describeItem(t)} back into stock now? The offer has expired, but the buyer may have accepted in time and the message may still be on its way. If it arrives later, the buyer is refunded. Otherwise the goods are released by themselves after the settle-by date.`,
    label: 'Release goods',
    run: (t) => api.cancelTrade(t.id, t.colony_id),
    done: 'The goods are back in stock.',
  },
  requestRefund: {
    title: 'Request cancellation',
    message: () =>
      'Send a signed cancellation request to the seller colony. You are refunded only when the seller colony confirms.',
    label: 'Send request',
    danger: true,
    signed: true,
    run: (t, user) => requestCancel(user, t),
    done: 'Cancellation request queued for relay.',
  },
  forceRefund: {
    title: 'Propose force refund',
    message: () =>
      'Repay the buyer without the seller colony’s confirmation. A second administrator must approve. This is new money: it counts as a mint against this colony’s cap, and the payment stays in escrow. If the seller colony sends a refund later, that mint is cancelled. If goods arrive instead, they belong to this colony.',
    label: 'Propose refund',
    danger: true,
    run: (t) => api.forceRefund(t.id),
    done: 'Force refund proposed; it now awaits a second approval.',
  },
}

// The seller colony refunds what exceeds its limit; that takes a round trip.
const creditWarning = (w, t) =>
  w &&
  `This payment will probably be refunded. ${t.seller_colony_name} lets your colony owe up to ${formatAmount(w.limit)}, and ${formatAmount(w.owed)} is owed or on its way already.`

export default function TradesPage() {
  const { user } = useSession()
  const notify = useNotify()
  const trades = useTrades()
  const users = useUsers()
  const actionsFor = (t) => tradeActions(user, t, users.data?.find((u) => u.id === t.buyer_user_id))
  const [params, setParams] = useSearchParams()
  const [filter, setFilter] = useState('all')
  const [search, setSearch] = useState('')
  const [selectedId, setSelectedId] = useState(null)
  const [pendingAction, setPendingAction] = useState(null) // { kind, trade }

  const accepting = useTrade(pendingAction?.kind === 'accept' ? pendingAction.trade : null)

  const creating = params.get('new') === '1'
  const setCreating = (on) => setParams(on ? { new: '1' } : {}, { replace: true })

  const run = useAction(({ kind, trade }) => ACTIONS[kind].run(trade, user), {
    onSuccess: (_, { kind }) => {
      notify.success(ACTIONS[kind].done)
      setPendingAction(null)
    },
  })

  const all = trades.data ?? []
  const counts = Object.fromEntries(Object.entries(FILTERS).map(([k, f]) => [k, all.filter(f).length]))
  const q = search.trim().toLowerCase()
  const rows = all
    .filter(FILTERS[filter])
    .filter(
      (t) =>
        !q ||
        [describeItem(t), t.seller_name, t.buyer_name, t.seller_colony_name, t.buyer_colony_name, t.id].some((v) =>
          String(v ?? '').toLowerCase().includes(q),
        ),
    )
  const selected = all.find((t) => tradeKey(t) === selectedId) ?? null

  const ask = (kind, trade) => {
    run.reset()
    setPendingAction({ kind, trade })
  }

  const actionButtons = (t) => {
    const a = actionsFor(t)
    return [
      a.accept && (
        <Button key="accept" variant="contained" size="small" onClick={() => ask('accept', t)}>
          Accept
        </Button>
      ),
      a.withdraw && (
        <Button key="withdraw" color="error" variant="outlined" size="small" onClick={() => ask('withdraw', t)}>
          Withdraw
        </Button>
      ),
      a.release && (
        <Button key="release" variant="outlined" size="small" onClick={() => ask('release', t)}>
          Release goods
        </Button>
      ),
      a.requestRefund && (
        <Button key="refund" variant="outlined" size="small" onClick={() => ask('requestRefund', t)}>
          Request cancellation
        </Button>
      ),
      a.forceRefund && (
        <Button key="force" color="warning" variant="outlined" size="small" onClick={() => ask('forceRefund', t)}>
          Force refund
        </Button>
      ),
    ].filter(Boolean)
  }

  const columns = [
    {
      field: 'asset',
      headerName: 'Item',
      flex: 1.2,
      minWidth: 180,
      renderCell: ({ row }) =>
        row.goods ? (
          <strong>{describeItem(row)}</strong>
        ) : (
          <span>
            <strong>{row.asset}</strong> <Typography component="span" variant="caption" color="text.secondary">unlisted</Typography>
          </span>
        ),
    },
    { field: 'seller', headerName: 'Seller', flex: 1.2, minWidth: 170, valueGetter: (_, r) => `${r.seller_name} · ${r.seller_colony_name}` },
    { field: 'buyer', headerName: 'Buyer', flex: 1.2, minWidth: 170, valueGetter: (_, r) => `${r.buyer_name} · ${r.buyer_colony_name}` },
    { field: 'price', headerName: 'Price', type: 'number', width: 110, valueFormatter: (v) => formatAmount(v) },
    // Someone who sees both colonies sees two records of the same trade.
    ...(isSuperAdmin(user)
      ? [
          {
            field: 'record',
            headerName: 'Record of',
            width: 130,
            valueGetter: (_, r) => (r.side === 'seller' ? r.seller_colony_name : r.buyer_colony_name),
          },
        ]
      : []),
    { field: 'status', headerName: 'Status', width: 190, renderCell: ({ value }) => <TradeStatusChip status={value} /> },
    {
      field: 'created_at',
      headerName: 'Created',
      width: 130,
      renderCell: ({ value }) => <Tooltip title={value}><span>{formatRelative(value)}</span></Tooltip>,
    },
    {
      field: 'actions',
      type: 'actions',
      width: 80,
      getActions: ({ row }) => {
        const a = actionsFor(row)
        const items = []
        if (a.accept) items.push(<GridActionsCellItem key="a" icon={<CheckCircleOutline color="success" />} label="Accept" onClick={() => ask('accept', row)} />)
        if (a.withdraw) items.push(<GridActionsCellItem key="w" icon={<BlockOutlined />} label="Withdraw offer" onClick={() => ask('withdraw', row)} showInMenu />)
        if (a.release) items.push(<GridActionsCellItem key="l" icon={<LockOpenOutlined />} label="Release goods" onClick={() => ask('release', row)} showInMenu />)
        if (a.requestRefund) items.push(<GridActionsCellItem key="r" icon={<UndoOutlined />} label="Request cancellation" onClick={() => ask('requestRefund', row)} showInMenu />)
        if (a.forceRefund) items.push(<GridActionsCellItem key="f" icon={<GavelOutlined />} label="Propose force refund" onClick={() => ask('forceRefund', row)} showInMenu />)
        return items
      },
    },
  ]

  const action = pendingAction && ACTIONS[pendingAction.kind]

  return (
    <>
      <PageHeader
        title="Trades"
        description="What your colony knows about each trade. News from the other colony arrives in relay bundles."
        actions={
          canTrade(user) && (
            <Button variant="contained" startIcon={<AddOutlined />} onClick={() => setCreating(true)}>
              New offer
            </Button>
          )
        }
      />
      <QueryError error={trades.error} onRetry={trades.refetch} />
      <Card>
        <Stack
          direction={{ xs: 'column', md: 'row' }}
          sx={{ px: 2, pt: 1, justifyContent: 'space-between', alignItems: { md: 'center' }, gap: 1 }}
        >
          <Tabs value={filter} onChange={(_, v) => setFilter(v)} sx={{ minHeight: 44, '& .MuiTab-root': { minHeight: 44 } }}>
            <Tab value="all" label={`All (${counts.all ?? 0})`} />
            <Tab value="open" label={`Open (${counts.open ?? 0})`} />
            <Tab value="completed" label={`Completed (${counts.completed ?? 0})`} />
            <Tab value="closed" label={`Closed (${counts.closed ?? 0})`} />
          </Tabs>
          <TextField
            placeholder="Search item, party or colony"
            value={search}
            onChange={(e) => setSearch(e.target.value)}
            sx={{ maxWidth: { md: 300 }, pb: { xs: 1, md: 0 } }}
            slotProps={{ input: { startAdornment: <InputAdornment position="start"><SearchOutlined fontSize="small" /></InputAdornment> } }}
          />
        </Stack>
        <Divider />
        <DataTable
          rows={rows}
          getRowId={tradeKey}
          columns={columns}
          loading={trades.isLoading}
          initialSort={[{ field: 'created_at', sort: 'desc' }]}
          onRowClick={({ row }) => setSelectedId(tradeKey(row))}
          sx={{ '& .MuiDataGrid-row': { cursor: 'pointer' } }}
          empty={{
            icon: SwapHorizOutlined,
            title: q || filter !== 'all' ? 'No matching trades' : 'No trades yet',
            description: q || filter !== 'all' ? 'Try another filter or search.' : 'Create an offer to start trading between colonies.',
          }}
        />
      </Card>

      <TradeDetailDrawer trade={selected} onClose={() => setSelectedId(null)} actions={selected && actionButtons(selected)} />
      {creating && <CreateOfferDialog open onClose={() => setCreating(false)} />}
      {action && (
        <ConfirmDialog
          warning={pendingAction.kind === 'accept' && creditWarning(accepting.data?.credit_warning, pendingAction.trade)}
          open
          onClose={() => setPendingAction(null)}
          title={action.title}
          message={`${action.message(pendingAction.trade)}${action.signed && user.signs_on_device ? ' You sign this with the key in this browser.' : ''}`}
          confirmLabel={action.label}
          danger={action.danger}
          onConfirm={() => run.mutate(pendingAction)}
          pending={run.isPending}
          error={run.error}
        />
      )}
    </>
  )
}
