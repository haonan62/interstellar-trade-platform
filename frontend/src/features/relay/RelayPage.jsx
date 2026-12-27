import { useRef, useState } from 'react'
import { Alert, Box, Button, Card, CardContent, CardHeader, Divider, Grid, List, ListItem, ListItemText, MenuItem, Stack, TextField, Typography } from '@mui/material'
import FileDownloadOutlined from '@mui/icons-material/FileDownloadOutlined'
import FileUploadOutlined from '@mui/icons-material/FileUploadOutlined'
import ContentCopyOutlined from '@mui/icons-material/ContentCopyOutlined'
import { api } from '../../api/endpoints'
import { useAction, useColonies, useDelivery, useExportedBundles, useHeldMessages } from '../../api/queries'
import { useSession } from '../../auth/SessionProvider'
import { canManageColony, hasRole } from '../../auth/permissions'
import PageHeader from '../../components/PageHeader'
import ConfirmDialog from '../../components/ConfirmDialog'
import { LoadingButton } from '../../components/LoadingButton'
import { useNotify } from '../../components/Notifications'
import { fontMono } from '../../app/theme'
import { peerName } from '../../lib/card'
import { formatDateTime, humanize } from '../../lib/format'

const MAX_BUNDLE_BYTES = 8 << 20 // server limit for /relay/import

function ColonySelect({ label, value, onChange, options }) {
  return (
    <TextField select label={label} value={value} onChange={(e) => onChange(e.target.value)}>
      {options.map((c) => (
        <MenuItem key={c.id} value={c.id}>
          {c.name}
        </MenuItem>
      ))}
    </TextField>
  )
}

function JsonBox({ slotProps, ...props }) {
  return (
    <TextField
      multiline
      minRows={12}
      maxRows={22}
      {...props}
      slotProps={{
        ...slotProps,
        htmlInput: { spellCheck: false, style: { fontFamily: fontMono, fontSize: 12, lineHeight: 1.5 }, ...slotProps?.htmlInput },
      }}
    />
  )
}

function downloadBundle(bundle) {
  const url = URL.createObjectURL(new Blob([JSON.stringify(bundle, null, 2)], { type: 'application/json' }))
  const a = Object.assign(document.createElement('a'), { href: url, download: `${bundle.id || 'bundle'}.json` })
  a.click()
  URL.revokeObjectURL(url)
}

// What a colony still has to export: messages without a confirmation, and
// confirmations for messages that arrived.
function DeliveryStatus({ colonyId, colonies }) {
  const delivery = useDelivery(colonyId)
  const source = colonies.find((c) => c.id === colonyId)
  if (!colonyId) return null
  if (delivery.error) return <Alert severity="error">{delivery.error.message}</Alert>
  if (!delivery.data) return null
  return (
    <Box>
      <Typography variant="subtitle2">Delivery</Typography>
      <Typography variant="body2" color="text.secondary">
        {delivery.data.length
          ? 'Every export includes all messages that the other colony has not confirmed. If a bundle was lost, export again.'
          : 'Everything is delivered and confirmed. Nothing to export.'}
      </Typography>
      <List dense disablePadding sx={{ maxHeight: 240, overflowY: 'auto' }}>
        {delivery.data.map((d) => (
          <ListItem key={d.peer_colony_id} disableGutters>
            <ListItemText
              primary={`${peerName(source, d.peer_colony_id, colonies)}: ${d.unconfirmed} unconfirmed message(s)`}
              secondary={[
                d.oldest_created_at && `oldest from ${formatDateTime(d.oldest_created_at)}`,
                d.receipts_due > 0 && `the next export confirms ${d.receipts_due} received message(s)`,
              ]
                .filter(Boolean)
                .join(' · ')}
            />
          </ListItem>
        ))}
      </List>
    </Box>
  )
}

// Bundles the server keeps: confirmed messages, and exports from before messages
// were confirmed. Neither is sent again by itself.
function StoredBundles({ colonyId, colonies }) {
  const exports = useExportedBundles(colonyId)
  const notify = useNotify()
  const [busy, setBusy] = useState('')
  const name = (cid) => peerName(colonies.find((c) => c.id === colonyId), cid, colonies)
  const again = async (bundleId) => {
    setBusy(bundleId)
    try {
      downloadBundle(await api.exportedBundle(bundleId))
    } catch (err) {
      notify.error(err.message)
    } finally {
      setBusy('')
    }
  }
  if (exports.error) return <Alert severity="error">{exports.error.message}</Alert>
  if (!exports.data?.length) return null
  return (
    <Box>
      <Typography variant="subtitle2">Stored bundles</Typography>
      <Typography variant="body2" color="text.secondary">
        Messages that are not sent again automatically. Only needed if the other colony lost them, for example after restoring a backup. Importing twice is safe.
      </Typography>
      <List dense disablePadding sx={{ maxHeight: 240, overflowY: 'auto' }}>
        {exports.data.map((b) => (
          <ListItem
            key={b.id}
            disableGutters
            secondaryAction={
              <Button size="small" disabled={busy === b.id} startIcon={<FileDownloadOutlined />} onClick={() => again(b.id)}>
                Download
              </Button>
            }
          >
            <ListItemText primary={`To ${name(b.to_colony_id)}: ${b.message_count} message(s)`} secondary={formatDateTime(b.exported_at)} />
          </ListItem>
        ))}
      </List>
    </Box>
  )
}

function ExportCard({ colonies, sources }) {
  const notify = useNotify()
  const [from, setFrom] = useState(sources.length === 1 ? sources[0].id : '')
  const [to, setTo] = useState('')
  const source = colonies.find((c) => c.id === from)
  // Includes peers whose trust was revoked: trades in progress still finish.
  const destinations = Object.keys({ ...source?.peer_names, ...source?.trusted_colonies })
    .filter((p) => p !== from)
    .map((p) => ({ id: p, name: peerName(source, p, colonies) }))
  const [bundle, setBundle] = useState(null)
  const [remaining, setRemaining] = useState(0)
  const exp = useAction(() => api.exportBundle({ colony_id: from, to_colony_id: to }), {
    onSuccess: ({ bundle: b, remaining: left }) => {
      setBundle(b)
      setRemaining(left)
      notify.success(`Exported ${b?.messages?.length ?? 0} message(s).`)
    },
  })
  const text = bundle ? JSON.stringify(bundle, null, 2) : ''
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(text)
      notify.info('Bundle copied to clipboard.')
    } catch {
      notify.error('Copy failed; select the text and copy it manually.')
    }
  }
  return (
    <Card sx={{ height: '100%' }}>
      <CardHeader title="Export outbound bundle" subheader="Collect the signed messages that another colony has not confirmed yet." />
      <Divider />
      <CardContent>
        <Stack spacing={2}>
          {exp.error && <Alert severity="error">{exp.error.message}</Alert>}
          <Stack direction={{ xs: 'column', sm: 'row' }} spacing={2}>
            <ColonySelect
              label="From colony"
              value={from}
              onChange={(v) => {
                setFrom(v)
                setTo('') // each colony has its own peers
              }}
              options={sources}
            />
            <ColonySelect label="To colony" value={to} onChange={setTo} options={destinations} />
          </Stack>
          <LoadingButton variant="contained" loading={exp.isPending} disabled={!from || !to} onClick={() => exp.mutate()} startIcon={<FileUploadOutlined />}>
            Generate bundle
          </LoadingButton>
          {bundle && (
            <>
              <Typography variant="body2" color="text.secondary">
                {bundle.messages?.length ?? 0} message(s)
                {bundle.receipt ? ' and confirmations for received messages' : ''}. Carry this file to the destination colony and import it there.
              </Typography>
              {remaining > 0 && (
                <Alert severity="warning">
                  {remaining} more message(s) did not fit in this bundle. Save it, then generate another; import them in order.
                </Alert>
              )}
              <JsonBox value={text} slotProps={{ input: { readOnly: true } }} />
              <Stack direction="row" spacing={1}>
                <Button variant="outlined" startIcon={<FileDownloadOutlined />} onClick={() => downloadBundle(bundle)}>
                  Download
                </Button>
                <Button variant="outlined" startIcon={<ContentCopyOutlined />} onClick={copy}>
                  Copy
                </Button>
              </Stack>
            </>
          )}
          <DeliveryStatus colonyId={from} colonies={colonies} />
          <StoredBundles colonyId={from} colonies={colonies} />
        </Stack>
      </CardContent>
    </Card>
  )
}

function ImportCard({ targets }) {
  const notify = useNotify()
  const fileRef = useRef(null)
  const [target, setTarget] = useState(targets.length === 1 ? targets[0].id : '')
  const [text, setText] = useState('')
  const [parseError, setParseError] = useState('')
  const [result, setResult] = useState(null)

  const imp = useAction(
    () => {
      const bundle = JSON.parse(text)
      return api.importBundle({ colony_id: target, bundle })
    },
    {
      onSuccess: (r) => {
        setResult(r)
        setText('')
        notify.success(`Imported ${r?.imported_count ?? 0} message(s).`)
      },
    },
  )

  const onText = (v) => {
    setText(v)
    setResult(null)
    if (!v.trim()) return setParseError('')
    try {
      const b = JSON.parse(v)
      setParseError(Array.isArray(b?.messages) ? '' : 'Bundle must contain a "messages" array.')
    } catch {
      setParseError('Not valid JSON.')
    }
  }
  const onFile = async (e) => {
    const f = e.target.files?.[0]
    e.target.value = ''
    if (!f) return
    if (f.size > MAX_BUNDLE_BYTES) return notify.error('Bundle is larger than the 8 MiB import limit.')
    onText(await f.text())
  }

  return (
    <Card sx={{ height: '100%' }}>
      <CardHeader title="Import inbound bundle" subheader="Verify and apply envelopes delivered from another colony." />
      <Divider />
      <CardContent>
        <Stack spacing={2}>
          {imp.error && <Alert severity="error">{imp.error.message}</Alert>}
          {result && (
            <Alert severity="success">
              Imported {result.imported_count} message(s)
              {result.confirmed ? `, ${result.confirmed} sent message(s) confirmed` : ''}
              {result.skipped_duplicates ? `, skipped ${result.skipped_duplicates} duplicate(s)` : ''}
              {result.refused_offers ? `, refused ${result.refused_offers} offer(s) because trust was revoked` : ''}
              {result.held ? `, held ${result.held} for an administrator (see below)` : ''}
              {result.generated_outbox ? `; ${result.generated_outbox} reply message(s) are now waiting for export` : ''}.
            </Alert>
          )}
          <ColonySelect label="Target colony" value={target} onChange={setTarget} options={targets} />
          <JsonBox
            label="Bundle JSON"
            placeholder='{"id": "...", "messages": [...]}'
            value={text}
            onChange={(e) => onText(e.target.value)}
            error={!!parseError}
            helperText={parseError || ' '}
          />
          <Stack direction="row" spacing={1}>
            <input ref={fileRef} type="file" accept="application/json,.json" hidden onChange={onFile} />
            <Button variant="outlined" startIcon={<FileUploadOutlined />} onClick={() => fileRef.current?.click()}>
              Load file
            </Button>
            <Box sx={{ flex: 1 }} />
            <LoadingButton variant="contained" loading={imp.isPending} disabled={!target || !text.trim() || !!parseError} onClick={() => imp.mutate()}>
              Import bundle
            </LoadingButton>
          </Stack>
        </Stack>
      </CardContent>
    </Card>
  )
}

// Verified messages that do not fit this colony's records, usually because an
// earlier bundle has not arrived.
function HeldMessages({ colony, colonies, canResolve }) {
  const notify = useNotify()
  const held = useHeldMessages(colony.id)
  const [discarding, setDiscarding] = useState(null)
  const act = useAction(({ h, discard }) => (discard ? api.discardHeld : api.retryHeld)(colony.id, h.envelope.id), {
    onSuccess: (r, { discard }) => {
      setDiscarding(null)
      if (discard) notify.success('Message discarded.')
      else if (r.resolved) notify.success('Message resolved.')
      else notify.info(`Still held: ${r.reason}.`)
    },
    onError: (err) => notify.error(err.message),
  })
  if (held.error) return <Alert severity="error">{held.error.message}</Alert>
  if (!held.data?.length) return null
  return (
    <Card sx={{ mt: 2 }}>
      <CardHeader
        title={`Messages held by ${colony.name}`}
        subheader="This colony could not apply them. If an earlier bundle is missing, import it first; they are then applied automatically."
      />
      <Divider />
      <List dense disablePadding>
        {held.data.map((h) => (
          <ListItem key={h.envelope.id} divider>
            <ListItemText
              primary={`${humanize(h.envelope.type)} from ${peerName(colony, h.envelope.from_colony_id, colonies)}`}
              secondary={`${h.reason} · trade ${h.trade_id || 'unknown'} · ${formatDateTime(h.held_at)}`}
            />
            {canResolve && (
              <Stack direction="row" spacing={1} sx={{ ml: 2, flexShrink: 0 }}>
                <Button size="small" disabled={act.isPending} onClick={() => act.mutate({ h })}>
                  Retry
                </Button>
                <Button size="small" color="error" disabled={act.isPending} onClick={() => setDiscarding(h)}>
                  Discard
                </Button>
              </Stack>
            )}
          </ListItem>
        ))}
      </List>
      {discarding && (
        <ConfirmDialog
          open
          onClose={() => setDiscarding(null)}
          title="Discard message"
          message="The message will never be applied, even if it is delivered again. If it is a refund or settlement, the payment stays in escrow."
          confirmLabel="Discard"
          danger
          onConfirm={() => act.mutate({ h: discarding, discard: true })}
          pending={act.isPending}
          error={act.error}
        />
      )}
    </Card>
  )
}

export default function RelayPage() {
  const { user } = useSession()
  const colonies = useColonies()
  const all = colonies.data ?? []
  // Relay operators and colony admins act for their own colony; super admins for any.
  const mine = all.filter((c) => canManageColony(user, c.id) || (hasRole(user, 'relay_operator') && user?.colony_id === c.id))

  return (
    <>
      <PageHeader
        title="Relay"
        description="There is no real-time link between colonies: messages travel as signed bundles that operators export and import."
      />
      <Grid container spacing={2}>
        <Grid size={{ xs: 12, lg: 6 }}>
          <ExportCard colonies={all} sources={mine} />
        </Grid>
        <Grid size={{ xs: 12, lg: 6 }}>
          <ImportCard targets={mine} />
        </Grid>
      </Grid>
      {mine.map((c) => (
        <HeldMessages key={c.id} colony={c} colonies={all} canResolve={canManageColony(user, c.id)} />
      ))}
    </>
  )
}
