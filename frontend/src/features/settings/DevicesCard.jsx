import { useEffect, useState } from 'react'
import { useQuery } from '@tanstack/react-query'
import { Alert, Button, Card, CardContent, CardHeader, Divider, Stack, TextField, Typography } from '@mui/material'
import { api } from '../../api/endpoints'
import { keys, useAction } from '../../api/queries'
import { useSession } from '../../auth/SessionProvider'
import { SoftChip } from '../../components/Chips'
import ConfirmDialog from '../../components/ConfirmDialog'
import FormDialog from '../../components/FormDialog'
import { useNotify } from '../../components/Notifications'
import { QueryError } from '../../components/QueryState'
import { createDeviceKey, loadDeviceKey } from '../../lib/deviceKey'
import { formatDateTime } from '../../lib/format'
import { signText } from '../../lib/signedText'

function AddDeviceDialog({ devices, onClose }) {
  const { user, refreshUser } = useSession()
  const notify = useNotify()
  const [form, setForm] = useState({ name: '', password: '', totp_code: '' })
  const set = (k) => (e) => setForm({ ...form, [k]: e.target.value })
  const add = useAction(
    async () => {
      const name = form.name.trim()
      // Reuse a key from an attempt that did not reach the server.
      const stored = await loadDeviceKey(user.id)
      const unused = stored && !devices.some((d) => d.public_key === stored.publicKey)
      const key = unused ? stored : await createDeviceKey(user.id)
      const signed = await signText(key, `itp/device/v1\nuser_id=${user.id}\nname=${name}`)
      const body = { name, password: form.password, signed }
      if (user.mfa_enabled) body.totp_code = form.totp_code
      return api.registerDevice(body)
    },
    {
      onSuccess: async () => {
        await refreshUser()
        notify.success('This browser now signs your trades.')
        onClose()
      },
    },
  )
  return (
    <FormDialog
      open
      onClose={onClose}
      title="Add this browser"
      description="Creates a signing key that never leaves this browser."
      submitLabel="Add"
      onSubmit={() => add.mutate()}
      pending={add.isPending}
      error={add.error}
      disabled={!form.name.trim() || !form.password || (user.mfa_enabled && form.totp_code.length !== 6)}
    >
      {!user.signs_on_device && (
        <Alert severity="warning">
          This cannot be undone: from now on only your own devices can sign your offers and acceptances, not the server or an administrator. If you
          lose a device, sign in on another one and add that.
        </Alert>
      )}
      <TextField label="Name" value={form.name} onChange={set('name')} placeholder="e.g. Work laptop" slotProps={{ htmlInput: { maxLength: 60 } }} />
      <TextField label="Password" type="password" value={form.password} onChange={set('password')} autoComplete="current-password" />
      {user.mfa_enabled && (
        <TextField
          label="Authentication code"
          value={form.totp_code}
          onChange={(e) => setForm({ ...form, totp_code: e.target.value.replace(/\D/g, '').slice(0, 6) })}
          autoComplete="one-time-code"
          helperText="If you just signed in with a code, wait for the next one."
          slotProps={{ htmlInput: { inputMode: 'numeric' } }}
        />
      )}
    </FormDialog>
  )
}

export default function DevicesCard() {
  const { user } = useSession()
  const notify = useNotify()
  const devices = useQuery({ queryKey: keys.devices, queryFn: api.devices })
  const [localKey, setLocalKey] = useState(null)
  const [adding, setAdding] = useState(false)
  const [revoking, setRevoking] = useState(null)

  useEffect(() => {
    loadDeviceKey(user.id).then((k) => setLocalKey(k?.publicKey ?? null), () => setLocalKey(null))
  }, [user.id, devices.data])

  const revoke = useAction((d) => api.revokeDevice(d.id), {
    onSuccess: () => {
      notify.success('Device revoked. It can no longer sign.')
      setRevoking(null)
    },
  })

  const all = devices.data ?? []
  const active = all.filter((d) => !d.revoked_at)
  const revoked = all.length - active.length
  const here = active.find((d) => d.public_key === localKey)

  return (
    <Card>
      <CardHeader
        title="Signing devices"
        subheader="Sign your trades with a key that only your device has."
        action={<SoftChip label={user.signs_on_device ? 'You sign' : 'Server signs'} tone={user.signs_on_device ? 'success' : 'default'} />}
      />
      <Divider />
      <CardContent>
        <QueryError error={devices.error} onRetry={devices.refetch} />
        <Stack spacing={2}>
          {user.signs_on_device && !here && devices.data && (
            <Alert severity="info">This browser cannot sign for you yet. Add it to offer or accept trades here.</Alert>
          )}
          {!user.signs_on_device && (
            <Typography variant="body2">The server signs for you now, so your signature does not prove that it was you. Add a device to change that.</Typography>
          )}
          {active.map((d) => (
            <Stack key={d.id} direction="row" spacing={2} sx={{ justifyContent: 'space-between', alignItems: 'center' }}>
              <div>
                <Typography variant="body2" sx={{ fontWeight: 600, overflowWrap: 'anywhere' }}>
                  {d.name}
                  {d === here && ' (this browser)'}
                </Typography>
                <Typography variant="caption" color="text.secondary">
                  Added {formatDateTime(d.created_at)}
                </Typography>
              </div>
              <Button color="error" size="small" onClick={() => { revoke.reset(); setRevoking(d) }}>
                Revoke
              </Button>
            </Stack>
          ))}
          {revoked > 0 && (
            <Typography variant="caption" color="text.secondary">
              {revoked} revoked
            </Typography>
          )}
          {!here && devices.data && (
            <div>
              <Button variant="contained" onClick={() => setAdding(true)}>
                Add this browser
              </Button>
            </div>
          )}
        </Stack>
      </CardContent>
      {adding && <AddDeviceDialog devices={all} onClose={() => setAdding(false)} />}
      {revoking && (
        <ConfirmDialog
          open
          onClose={() => setRevoking(null)}
          title="Revoke device"
          message={`"${revoking.name}" can no longer sign for you. Trades it signed before stay valid.${active.length === 1 ? ' It is your last device: add another before you trade again.' : ''}`}
          confirmLabel="Revoke"
          danger
          onConfirm={() => revoke.mutate(revoking)}
          pending={revoke.isPending}
          error={revoke.error}
        />
      )}
    </Card>
  )
}
