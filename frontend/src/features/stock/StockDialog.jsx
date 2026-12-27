import { useState } from 'react'
import { Alert, InputAdornment, MenuItem, TextField } from '@mui/material'
import { api } from '../../api/endpoints'
import { useAction, useDirectory } from '../../api/queries'
import { useSession } from '../../auth/SessionProvider'
import { canManageColony } from '../../auth/permissions'
import FormDialog from '../../components/FormDialog'
import { useNotify } from '../../components/Notifications'
import { assetKey, formatQuantity, heldBy, parseQuantity } from '../../lib/stock'

const CHANGES = {
  add: {
    title: 'Add stock',
    description: 'Enter goods that were mined or delivered. The ledger records who did it and why.',
    run: api.addStock,
    doing: 'adding',
    done: 'Added',
    example: 'For example: mined in sector 4',
  },
  remove: {
    title: 'Remove stock',
    description: 'Take goods that were used or lost out of the books. The ledger records who did it and why.',
    run: api.removeStock,
    doing: 'removing',
    done: 'Removed',
    example: 'For example: used in the smelter',
  },
  assign: {
    title: 'Assign goods',
    description: 'Give a user goods that arrived after their buyer was repaid by a force refund. The colony holds them until then.',
    run: api.assignStock,
    doing: 'assigning',
    done: 'Assigned',
    example: 'For example: the buyer paid for them after all',
  },
}

// Changes what a user holds. preset: a holding or an asset type.
export default function StockDialog({ change: kind, stock, preset, onClose }) {
  const copy = CHANGES[kind]
  const { user } = useSession()
  const notify = useNotify()
  const dir = useDirectory()
  const manageable = dir.colonies.filter((c) => !c.card_only && canManageColony(user, c.id))
  const [form, setForm] = useState({
    colony_id: preset?.colony_id ?? (manageable.length === 1 ? manageable[0].id : ''),
    asset: preset ? assetKey(preset) : '',
    user_id: preset?.user_id ?? '',
    quantity: '',
    reason: '',
  })
  const assets = stock.assets.filter((a) => a.colony_id === form.colony_id)
  const asset = assets.find((a) => assetKey(a) === form.asset)
  const members = dir.users.filter((u) => u.colony_id === form.colony_id)
  const quantity = parseQuantity(form.quantity)
  const held = heldBy(stock.holdings, form.colony_id, form.user_id, form.asset)
  const chosen = asset && form.user_id
  const available = kind === 'assign' ? asset?.colony_held : held
  const tooMuch = kind !== 'add' && chosen && quantity > available
  const badQuantity = form.quantity !== '' && quantity == null
  const valid = chosen && quantity != null && !tooMuch && form.reason.trim()

  const change = useAction(
    () =>
      copy.run({
        colony_id: form.colony_id,
        user_id: form.user_id,
        origin_colony_id: asset.origin_colony_id,
        code: asset.code,
        quantity,
        reason: form.reason,
      }),
    {
      onSuccess: (res) => {
        const what = `${formatQuantity(quantity, asset.unit)} of ${asset.name}`
        notify.success(
          res.status === 202
            ? `Dual control is on: ${copy.doing} ${what} awaits a second administrator.`
            : `${copy.done} ${what}.`,
        )
        onClose()
      },
    },
  )

  return (
    <FormDialog
      open
      onClose={onClose}
      title={copy.title}
      description={copy.description}
      submitLabel={copy.title}
      onSubmit={() => change.mutate()}
      pending={change.isPending}
      error={change.error}
      disabled={!valid}
    >
      <TextField select label="Colony" value={form.colony_id} onChange={(e) => setForm({ ...form, colony_id: e.target.value, asset: '', user_id: '' })}>
        {manageable.map((c) => (
          <MenuItem key={c.id} value={c.id}>
            {c.name}
          </MenuItem>
        ))}
      </TextField>
      <TextField
        select
        label="Asset type"
        value={form.asset}
        onChange={(e) => setForm({ ...form, asset: e.target.value })}
        disabled={!form.colony_id || !assets.length}
        helperText={form.colony_id && !assets.length ? 'This colony has no asset types yet.' : undefined}
      >
        {assets.map((a) => (
          <MenuItem key={assetKey(a)} value={assetKey(a)}>
            {a.origin_name} / {a.code}: {a.name}
          </MenuItem>
        ))}
      </TextField>
      <TextField
        select
        label="Holder"
        value={form.user_id}
        onChange={(e) => setForm({ ...form, user_id: e.target.value })}
        disabled={!form.colony_id}
        helperText={chosen ? `Holds ${formatQuantity(held, asset.unit)}` : ' '}
      >
        {members.map((u) => (
          <MenuItem key={u.id} value={u.id}>
            {u.display_name || u.username}
          </MenuItem>
        ))}
      </TextField>
      <TextField
        label="Quantity"
        value={form.quantity}
        onChange={(e) => setForm({ ...form, quantity: e.target.value })}
        error={badQuantity || !!tooMuch}
        helperText={badQuantity ? 'A whole number from 1' : tooMuch ? `${kind === 'assign' ? 'The colony' : 'The holder'} has only ${formatQuantity(available, asset.unit)}` : ' '}
        slotProps={{ htmlInput: { inputMode: 'numeric' }, input: { endAdornment: asset && <InputAdornment position="end">{asset.unit}</InputAdornment> } }}
      />
      <TextField
        label="Reason"
        value={form.reason}
        onChange={(e) => setForm({ ...form, reason: e.target.value })}
        helperText={copy.example}
        slotProps={{ htmlInput: { maxLength: 200 } }}
      />
      {dir.colonyById[form.colony_id]?.require_dual_control && (
        <Alert severity="info">This colony requires dual control: a second administrator must approve.</Alert>
      )}
    </FormDialog>
  )
}
