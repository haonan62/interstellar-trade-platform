import { useState } from 'react'
import { InputAdornment, MenuItem, TextField } from '@mui/material'
import { useAction, useDirectory, useStock } from '../../api/queries'
import { useSession } from '../../auth/SessionProvider'
import { isSuperAdmin } from '../../auth/permissions'
import FormDialog from '../../components/FormDialog'
import { useNotify } from '../../components/Notifications'
import { peerName } from '../../lib/card'
import { assetKey, formatQuantity, parseQuantity } from '../../lib/stock'
import { createOffer } from './signedActions'

const UNLISTED = 'unlisted'

const TTL_OPTIONS = [
  { label: 'Default (7 days)', value: 0 },
  { label: '1 hour', value: 3600 },
  { label: '1 day', value: 86400 },
  { label: '3 days', value: 3 * 86400 },
  { label: '30 days', value: 30 * 86400 },
]

const SETTLE_OPTIONS = [
  { label: 'Default (30 days)', value: 0 },
  { label: '7 days', value: 7 * 86400 },
  { label: '90 days', value: 90 * 86400 },
  { label: '1 year', value: 365 * 86400 },
]

export default function CreateOfferDialog({ open, onClose }) {
  const { user } = useSession()
  const notify = useNotify()
  const dir = useDirectory()
  const initial = { seller_user_id: isSuperAdmin(user) ? '' : (user?.id ?? ''), buyer_address: '', item: '', quantity: '', asset: '', price: '', ttl_seconds: 0, settle_within_seconds: 0 }
  const [form, setForm] = useState(initial)
  const set = (k) => (e) => setForm({ ...form, [k]: e.target.value })

  // Only a super admin may create an offer on someone else's behalf, and only
  // while that user has no device of their own to sign with.
  const sellers = isSuperAdmin(user)
    ? dir.users.filter((u) => u.colony_id && u.active !== false && (!u.signs_on_device || u.id === user.id))
    : dir.users.filter((u) => u.id === user?.id)
  const seller = dir.userById[form.seller_user_id]
  const colony = dir.colonyById[seller?.colony_id]
  const peerNames = Object.fromEntries(
    Object.keys(colony?.trusted_colonies ?? {})
      .filter((p) => p !== colony.id) // a colony lists itself too
      .map((p) => [p, peerName(colony, p, dir.colonies)]),
  )
  const peers = Object.values(peerNames)
  const stock = useStock()
  const holdings = (stock.data?.holdings ?? []).filter((h) => h.user_id === form.seller_user_id && h.quantity > 0)
  // Without stock there is only one choice.
  const item = form.item || (stock.isLoading || holdings.length ? '' : UNLISTED)
  const holding = holdings.find((h) => assetKey(h) === item)
  const quantity = parseQuantity(form.quantity)
  const badQuantity = form.quantity !== '' && quantity == null
  const tooMuch = holding && quantity > holding.quantity
  const label = (u) => `${u.display_name || u.username} · ${dir.colonyName(u.colony_id)}`

  const create = useAction(
    () => {
      const body = {
        seller_user_id: form.seller_user_id,
        buyer_address: form.buyer_address.trim(),
        price: Number(form.price),
      }
      if (holding) body.goods = { origin_colony_id: holding.origin_colony_id, code: holding.code, quantity }
      else body.asset = form.asset.trim()
      if (form.ttl_seconds) body.ttl_seconds = Number(form.ttl_seconds)
      if (form.settle_within_seconds) body.settle_within_seconds = Number(form.settle_within_seconds)
      return createOffer(user, body, peerNames, holding && { ...holding, quantity })
    },
    {
      onSuccess: () => {
        notify.success('Offer created. Export a relay bundle to deliver it to the buyer colony.')
        setForm(initial)
        onClose()
      },
    },
  )

  const price = Number(form.price)
  const valid = form.seller_user_id && /^.+@.+$/.test(form.buyer_address.trim()) && (holding ? quantity != null && !tooMuch : item === UNLISTED && form.asset.trim()) && Number.isInteger(price) && price > 0

  return (
    <FormDialog
      open={open}
      onClose={() => {
        create.reset()
        onClose()
      }}
      title="New trade offer"
      description={`${user?.signs_on_device ? 'You sign the offer with the key in this browser' : 'The seller signs the offer'}; the buyer's funds move into escrow when they accept. Goods from stock are set aside until the trade is decided.`}
      submitLabel="Create offer"
      onSubmit={() => create.mutate()}
      pending={create.isPending}
      error={create.error}
      disabled={!valid}
      maxWidth="sm"
    >
      <TextField select label="Seller" value={form.seller_user_id} onChange={(e) => setForm({ ...form, seller_user_id: e.target.value, item: '', quantity: '' })} disabled={!isSuperAdmin(user)}>
        {sellers.map((u) => (
          <MenuItem key={u.id} value={u.id}>
            {label(u)}
          </MenuItem>
        ))}
      </TextField>
      <TextField
        label="Buyer"
        value={form.buyer_address}
        onChange={set('buyer_address')}
        placeholder="username@colony"
        helperText={
          !seller || peers.length
            ? `The buyer's colony answers if there is no such user.${peers.length ? ` Trusted colonies: ${peers.join(', ')}` : ''}`
            : `${colony?.name ?? 'This colony'} trusts no other colony yet.`
        }
        slotProps={{ htmlInput: { autoCapitalize: 'none', autoCorrect: 'off', spellCheck: false } }}
      />
      <TextField
        select
        label="What is sold"
        value={item}
        onChange={(e) => setForm({ ...form, item: e.target.value, quantity: '' })}
        disabled={!seller}
        helperText={item === UNLISTED ? 'Only a description. No colony keeps track of it or checks that it is delivered.' : undefined}
      >
        {holdings.map((h) => (
          <MenuItem key={assetKey(h)} value={assetKey(h)}>
            {h.name} ({h.code}) from {h.origin_name} · {formatQuantity(h.quantity, h.unit)} in stock
          </MenuItem>
        ))}
        <MenuItem value={UNLISTED}>Unlisted item</MenuItem>
      </TextField>
      {item === UNLISTED && (
        <TextField
          label="Description"
          value={form.asset}
          onChange={set('asset')}
          placeholder="e.g. habitat-design-v2"
          slotProps={{ htmlInput: { maxLength: 200 } }}
        />
      )}
      {holding && (
        <TextField
          label="Quantity"
          value={form.quantity}
          onChange={set('quantity')}
          error={badQuantity || !!tooMuch}
          helperText={badQuantity ? 'A whole number from 1' : tooMuch ? `The seller has only ${formatQuantity(holding.quantity, holding.unit)}` : ' '}
          slotProps={{ htmlInput: { inputMode: 'numeric' }, input: { endAdornment: <InputAdornment position="end">{holding.unit}</InputAdornment> } }}
        />
      )}
      <TextField
        label={holding ? 'Price for all of it' : 'Price'}
        type="number"
        value={form.price}
        onChange={set('price')}
        slotProps={{
          htmlInput: { min: 1, step: 1 },
          input: { endAdornment: <InputAdornment position="end">credits</InputAdornment> },
        }}
      />
      <TextField select label="Offer expires after" value={form.ttl_seconds} onChange={set('ttl_seconds')}>
        {TTL_OPTIONS.map((o) => (
          <MenuItem key={o.value} value={o.value}>
            {o.label}
          </MenuItem>
        ))}
      </TextField>
      <TextField
        select
        label="Credit late deliveries for"
        value={form.settle_within_seconds}
        onChange={set('settle_within_seconds')}
        helperText="After the offer expires, an acceptance signed in time still counts for this long."
      >
        {SETTLE_OPTIONS.map((o) => (
          <MenuItem key={o.value} value={o.value}>
            {o.label}
          </MenuItem>
        ))}
      </TextField>
    </FormDialog>
  )
}
