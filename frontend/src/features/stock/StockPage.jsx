import { useState } from 'react'
import { Alert, Box, Button, Card, Divider, Stack, Tab, Tabs } from '@mui/material'
import AddOutlined from '@mui/icons-material/AddOutlined'
import Inventory2Outlined from '@mui/icons-material/Inventory2Outlined'
import { useStock } from '../../api/queries'
import { useSession } from '../../auth/SessionProvider'
import { canManageColony, isAdmin } from '../../auth/permissions'
import PageHeader from '../../components/PageHeader'
import DataTable from '../../components/DataTable'
import { QueryError } from '../../components/QueryState'
import { formatAmount } from '../../lib/format'
import { assetKey, formatQuantity } from '../../lib/stock'
import AssetDialog from './AssetDialog'
import StockDialog from './StockDialog'

const NONE = { assets: [], holdings: [] }

const assetColumns = [
  {
    field: 'code',
    headerName: 'Asset',
    flex: 1.2,
    minWidth: 180,
    valueGetter: (_, r) => `${r.name} ${r.code}`,
    renderCell: ({ row }) => (
      <Box>
        <strong>{row.name}</strong>
        <Box component="span" sx={{ color: 'text.secondary', ml: 1 }}>
          {row.code}
        </Box>
      </Box>
    ),
  },
  { field: 'origin_name', headerName: 'Origin', flex: 0.7, minWidth: 100 },
]

const quantity = (field, headerName) => ({
  field,
  headerName,
  type: 'number',
  width: 125,
  renderCell: ({ value, row }) => (
    <Box component="span" sx={{ fontVariantNumeric: 'tabular-nums' }}>
      {formatQuantity(value, row.unit)}
    </Box>
  ),
})

export default function StockPage() {
  const { user } = useSession()
  const query = useStock()
  const stock = query.data ?? NONE
  const [tab, setTab] = useState('holdings')
  const [dialog, setDialog] = useState(null) // { type: 'asset' | 'add' | 'remove' | 'assign', preset }
  const admin = isAdmin(user)
  const close = () => setDialog(null)

  const actions = (buttons) =>
    admin
      ? [
          {
            field: 'actions',
            headerName: '',
            width: 90 * buttons.length + 20,
            sortable: false,
            renderCell: ({ row }) =>
              canManageColony(user, row.colony_id) && (
                <Stack direction="row" spacing={0.5}>
                  {buttons.filter(([type]) => type !== 'assign' || row.colony_held > 0).map(([type, label]) => (
                    <Button key={type} size="small" color={type === 'remove' ? 'error' : 'primary'} onClick={() => setDialog({ type, preset: row })}>
                      {label}
                    </Button>
                  ))}
                </Stack>
              ),
          },
        ]
      : []

  const holdings = [
    {
      field: 'username',
      headerName: 'Holder',
      flex: 1,
      minWidth: 150,
      valueGetter: (_, r) => r.display_name || r.username,
      renderCell: ({ row, value }) => (
        <span>
          {value}
          {row.user_id === user?.id && ' (you)'}
        </span>
      ),
    },
    ...assetColumns,
    { field: 'colony_name', headerName: 'Kept in', flex: 0.7, minWidth: 100 },
    quantity('quantity', 'Quantity'),
    ...actions([['add', 'Add'], ['remove', 'Remove']]),
  ]
  const types = [
    ...assetColumns,
    { field: 'colony_name', headerName: 'Kept in', flex: 0.7, minWidth: 100 },
    quantity('in_stock', 'In stock'),
    quantity('locked', 'In offers'),
    quantity('colony_held', 'Unassigned'),
    ...actions([['add', 'Add'], ['assign', 'Assign']]),
    quantity('added', 'Added'),
    quantity('removed', 'Removed'),
    quantity('received', 'Bought'),
    quantity('sent', 'Sold'),
  ]

  return (
    <>
      <PageHeader
        title="Stock"
        description="Goods held in your colony. An origin is a label, not proof of where goods come from. Goods in open offers are set aside and not shown as held."
        actions={
          admin && (
            <Stack direction="row" spacing={1}>
              <Button variant="outlined" onClick={() => setDialog({ type: 'asset' })}>
                New asset type
              </Button>
              <Button variant="contained" startIcon={<AddOutlined />} disabled={!stock.assets.length} onClick={() => setDialog({ type: 'add' })}>
                Add stock
              </Button>
            </Stack>
          )
        }
      />
      <QueryError error={query.error} onRetry={query.refetch} />
      {admin && stock.assets.some((a) => a.colony_held > 0) && (
        <Alert severity="info" sx={{ mb: 2 }}>
          Goods arrived for a buyer who had already been repaid by a force refund. The colony holds them until you assign them, under Asset types.
        </Alert>
      )}
      <Card>
        <Tabs value={tab} onChange={(_, v) => setTab(v)} sx={{ px: 2, minHeight: 44, '& .MuiTab-root': { minHeight: 44 } }}>
          <Tab value="holdings" label={`Holdings (${formatAmount(stock.holdings.length)})`} />
          <Tab value="types" label={`Asset types (${formatAmount(stock.assets.length)})`} />
        </Tabs>
        <Divider />
        <DataTable
          key={tab}
          rows={tab === 'holdings' ? stock.holdings : stock.assets}
          columns={tab === 'holdings' ? holdings : types}
          getRowId={(r) => `${r.colony_id}:${r.user_id ?? ''}:${assetKey(r)}`}
          loading={query.isLoading}
          pageSize={25}
          empty={{
            icon: Inventory2Outlined,
            title: tab === 'holdings' ? 'Nothing in stock' : 'No asset types',
            description: !admin
              ? 'An administrator of your colony adds goods.'
              : stock.assets.length
                ? 'Add goods that were mined or delivered.'
                : 'Create an asset type first, for example Iron ore in kg.',
          }}
        />
      </Card>
      {dialog?.type === 'asset' && <AssetDialog onClose={close} />}
      {dialog && dialog.type !== 'asset' && (
        <StockDialog change={dialog.type} preset={dialog.preset} stock={stock} onClose={close} />
      )}
    </>
  )
}
