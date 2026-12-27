import { useState } from 'react'
import { MenuItem, TextField } from '@mui/material'
import { api } from '../../api/endpoints'
import { useAction, useDirectory } from '../../api/queries'
import { useSession } from '../../auth/SessionProvider'
import { canManageColony } from '../../auth/permissions'
import FormDialog from '../../components/FormDialog'
import { useNotify } from '../../components/Notifications'
import { validCode } from '../../lib/stock'

export default function AssetDialog({ onClose }) {
  const { user } = useSession()
  const notify = useNotify()
  const dir = useDirectory()
  const manageable = dir.colonies.filter((c) => !c.card_only && canManageColony(user, c.id))
  const [form, setForm] = useState({ colony_id: manageable.length === 1 ? manageable[0].id : '', code: '', name: '', unit: '' })
  const set = (field) => (e) => setForm({ ...form, [field]: e.target.value })
  const badCode = form.code !== '' && !validCode(form.code)
  const valid = form.colony_id && validCode(form.code) && form.name.trim() && form.unit.trim()

  const define = useAction(() => api.defineAsset(form.colony_id, { code: form.code, name: form.name, unit: form.unit }), {
    onSuccess: (a) => {
      notify.success(`${a.name} (${a.code}) can now be added to stock.`)
      onClose()
    },
  })

  return (
    <FormDialog
      open
      onClose={onClose}
      title="New asset type"
      description="A kind of goods that comes from this colony. It cannot be changed later."
      submitLabel="Create type"
      onSubmit={() => define.mutate()}
      pending={define.isPending}
      error={define.error}
      disabled={!valid}
    >
      <TextField select label="Colony" value={form.colony_id} onChange={set('colony_id')}>
        {manageable.map((c) => (
          <MenuItem key={c.id} value={c.id}>
            {c.name}
          </MenuItem>
        ))}
      </TextField>
      <TextField
        label="Code"
        value={form.code}
        onChange={(e) => setForm({ ...form, code: e.target.value.toUpperCase() })}
        error={badCode}
        helperText={badCode ? 'Up to 16 letters, digits or dashes; no dash at the start' : 'Short and unique in the colony, for example ORE'}
        slotProps={{ htmlInput: { maxLength: 16 } }}
      />
      <TextField label="Name" value={form.name} onChange={set('name')} helperText="For example Iron ore" slotProps={{ htmlInput: { maxLength: 60 } }} />
      <TextField label="Unit" value={form.unit} onChange={set('unit')} helperText="Quantities are whole numbers of this, for example kg" slotProps={{ htmlInput: { maxLength: 20 } }} />
    </FormDialog>
  )
}
