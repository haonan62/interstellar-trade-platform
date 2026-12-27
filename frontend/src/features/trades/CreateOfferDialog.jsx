import { useState } from 'react'
import { InputAdornment, MenuItem, TextField } from '@mui/material'
import { useAction, useDirectory } from '../../api/queries'
import { useSession } from '../../auth/SessionProvider'
import { isSuperAdmin } from '../../auth/permissions'
import FormDialog from '../../components/FormDialog'
import { useNotify } from '../../components/Notifications'
import { peerName } from '../../lib/card'
import { createOffer } from './signedActions'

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
  const initial = { seller_user_id: isSuperAdmin(user) ? '' : (user?.id ?? ''), buyer_address: '', asset: '', price: '', ttl_seconds: 0, settle_within_seconds: 0 }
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
  const label = (u) => `${u.display_name || u.username} · ${dir.colonyName(u.colony_id)}`

  const create = useAction(
    () => {
      const body = {
        seller_user_id: form.seller_user_id,
        buyer_address: form.buyer_address.trim(),
        asset: form.asset.trim(),
        price: Number(form.price),
      }
      if (form.ttl_seconds) body.ttl_seconds = Number(form.ttl_seconds)
      if (form.settle_within_seconds) body.settle_within_seconds = Number(form.settle_within_seconds)
      return createOffer(user, body, peerNames)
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
  const valid = form.seller_user_id && /^.+@.+$/.test(form.buyer_address.trim()) && form.asset.trim() && Number.isInteger(price) && price > 0

  return (
    <FormDialog
      open={open}
      onClose={() => {
        create.reset()
        onClose()
      }}
      title="New trade offer"
      description={`${user?.signs_on_device ? 'You sign the offer with the key in this browser' : 'The seller signs the offer'}; the buyer's funds move into escrow when they accept.`}
      submitLabel="Create offer"
      onSubmit={() => create.mutate()}
      pending={create.isPending}
      error={create.error}
      disabled={!valid}
      maxWidth="sm"
    >
      <TextField select label="Seller" value={form.seller_user_id} onChange={set('seller_user_id')} disabled={!isSuperAdmin(user)}>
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
      <TextField label="Asset" value={form.asset} onChange={set('asset')} placeholder="e.g. habitat-design-v2" slotProps={{ htmlInput: { maxLength: 200 } }} />
      <TextField
        label="Price"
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
