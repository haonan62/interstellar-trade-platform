import { useState } from 'react'
import { Alert, Box, Button, Checkbox, FormControlLabel, MenuItem, Switch, TextField } from '@mui/material'
import ContentCopyOutlined from '@mui/icons-material/ContentCopyOutlined'
import { api } from '../../api/endpoints'
import { useAction, useColonies } from '../../api/queries'
import FormDialog from '../../components/FormDialog'
import { useNotify } from '../../components/Notifications'
import { fontMono } from '../../app/theme'
import { cardOf, parseCard, peerName } from '../../lib/card'
import { formatAmount } from '../../lib/format'

export function CreateColonyDialog({ open, onClose }) {
  const notify = useNotify()
  const [name, setName] = useState('')
  const create = useAction(() => api.createColony({ name: name.trim() }), {
    onSuccess: (c) => {
      notify.success(`Colony ${c?.name ?? name} created.`)
      onClose()
    },
  })
  return (
    <FormDialog
      open={open}
      onClose={onClose}
      title="Create colony"
      description="A colony gets its own signing key, ledger and accounts."
      submitLabel="Create colony"
      onSubmit={() => create.mutate()}
      pending={create.isPending}
      error={create.error}
      disabled={!name.trim()}
    >
      <TextField label="Colony name" value={name} onChange={(e) => setName(e.target.value)} placeholder="e.g. Proxima Base" autoFocus />
    </FormDialog>
  )
}

const OTHER = 'card'

export function TrustPeerDialog({ colony, onClose }) {
  const notify = useNotify()
  const colonies = useColonies()
  const candidates = (colonies.data ?? []).filter((c) => c.id !== colony.id && !colony.trusted_colonies?.[c.id])
  const [choice, setChoice] = useState('')
  const [text, setText] = useState('')
  const [compared, setCompared] = useState(false)
  const byCard = choice === OTHER
  const { card, error: cardError } = parseCard(text)
  const trust = useAction(() => api.trustPeer(colony.id, byCard ? { card } : { peer_colony_id: choice }), {
    onSuccess: () => {
      notify.success('Trust link saved.')
      onClose()
    },
  })
  return (
    <FormDialog
      open
      onClose={onClose}
      title={`Trust a peer of ${colony.name}`}
      description="The colony will accept messages signed by the peer's key. Trust is one-directional: the peer must also trust this colony before they can trade."
      submitLabel="Trust colony"
      onSubmit={() => trust.mutate()}
      pending={trust.isPending}
      error={trust.error}
      disabled={byCard ? !card || !compared : !choice}
      maxWidth="sm"
    >
      <TextField select label="Peer colony" value={choice} onChange={(e) => setChoice(e.target.value)}>
        {candidates.map((c) => (
          <MenuItem key={c.id} value={c.id}>
            {c.name}
          </MenuItem>
        ))}
        <MenuItem value={OTHER}>A colony on another server…</MenuItem>
      </TextField>
      {byCard && (
        <TextField
          label="Colony card"
          multiline
          minRows={5}
          maxRows={8}
          value={text}
          onChange={(e) => {
            setText(e.target.value)
            setCompared(false)
          }}
          error={!!cardError}
          helperText={cardError ?? 'Paste the card you received from the other colony.'}
        />
      )}
      {byCard && card && (
        <>
          <Alert severity="warning">
            The fingerprint for <strong>{card.name}</strong> is
            <Fingerprint value={card.fingerprint} />
            Read it to the other colony&apos;s administrator over a different channel. If it differs, do not continue.
          </Alert>
          <FormControlLabel
            control={<Checkbox checked={compared} onChange={(e) => setCompared(e.target.checked)} />}
            label="I compared the fingerprint and it matches"
          />
        </>
      )}
    </FormDialog>
  )
}

const Fingerprint = ({ value }) => (
  <Box sx={{ fontFamily: fontMono, fontSize: '0.875rem', my: 0.5, overflowWrap: 'anywhere' }}>{value}</Box>
)

export function ColonyCardDialog({ colony, onClose }) {
  const notify = useNotify()
  const text = JSON.stringify(cardOf(colony), null, 2)
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(text)
      notify.info('Card copied to clipboard.')
    } catch {
      notify.error('Copy failed; select the text and copy it manually.')
    }
  }
  return (
    <FormDialog
      open
      onClose={onClose}
      title={`Colony card · ${colony.name}`}
      description="Send this to an administrator of a colony on another server so that they can trust this one. It contains no secrets."
      maxWidth="sm"
    >
      <TextField label="Card" multiline value={text} slotProps={{ input: { readOnly: true }, htmlInput: { style: { fontFamily: fontMono, fontSize: 12 } } }} />
      <Alert severity="info">
        They should confirm this fingerprint with you over a different channel:
        <Fingerprint value={colony.fingerprint} />
      </Alert>
      <Button variant="outlined" startIcon={<ContentCopyOutlined />} onClick={copy} sx={{ alignSelf: 'flex-start' }}>
        Copy card
      </Button>
    </FormDialog>
  )
}

export function RevokeTrustDialog({ colony, onClose }) {
  const notify = useNotify()
  const colonies = useColonies()
  const [peer, setPeer] = useState('')
  const peers = Object.keys(colony.trusted_colonies ?? {})
    .filter((p) => p !== colony.id)
    .map((p) => ({ id: p, name: peerName(colony, p, colonies.data) }))
  const revoke = useAction(() => api.revokeTrust(colony.id, peer), {
    onSuccess: () => {
      notify.success('Trust revoked.')
      onClose()
    },
  })
  return (
    <FormDialog
      open
      onClose={onClose}
      title={`Revoke a trust link of ${colony.name}`}
      description="New trades with the peer stop at once. Payments from the peer that have not been credited yet are refunded; trades already settling can still finish."
      submitLabel="Revoke trust"
      onSubmit={() => revoke.mutate()}
      pending={revoke.isPending}
      error={revoke.error}
      disabled={!peer}
    >
      <TextField select label="Peer colony" value={peer} onChange={(e) => setPeer(e.target.value)}>
        {peers.map((c) => (
          <MenuItem key={c.id} value={c.id}>
            {c.name}
          </MenuItem>
        ))}
      </TextField>
    </FormDialog>
  )
}

export function PolicyDialog({ colony, onClose }) {
  const notify = useNotify()
  const [mintCap, setMintCap] = useState(String(colony.mint_cap ?? ''))
  const [dual, setDual] = useState(!!colony.require_dual_control)
  const cap = Number(mintCap)
  const capChanged = mintCap !== '' && cap !== colony.mint_cap
  const dualChanged = dual !== !!colony.require_dual_control
  const valid = (capChanged || dualChanged) && (!capChanged || (Number.isInteger(cap) && cap >= (colony.minted_total ?? 0) && cap > 0))

  const save = useAction(
    () => {
      const body = {}
      if (capChanged) body.mint_cap = cap
      if (dualChanged) body.require_dual_control = dual
      return api.setPolicy(colony.id, body)
    },
    {
      onSuccess: (res) => {
        notify.success(res.status === 202 ? 'Policy change proposed; a second administrator must approve.' : 'Policy updated.')
        onClose()
      },
    },
  )

  return (
    <FormDialog
      open
      onClose={onClose}
      title={`Supply policy · ${colony.name}`}
      description="Limits how much money can ever be minted in this colony and whether changes need a second approver."
      submitLabel="Save policy"
      onSubmit={() => save.mutate()}
      pending={save.isPending}
      error={save.error}
      disabled={!valid}
    >
      <TextField
        label="Mint cap"
        type="number"
        value={mintCap}
        onChange={(e) => setMintCap(e.target.value)}
        helperText={`Already minted: ${formatAmount(colony.minted_total ?? 0)}. The cap cannot go below that.`}
        slotProps={{ htmlInput: { min: colony.minted_total ?? 1, step: 1 } }}
      />
      <FormControlLabel
        control={<Switch checked={dual} onChange={(e) => setDual(e.target.checked)} />}
        label="Require dual control for mints, refunds and policy changes"
      />
      {colony.require_dual_control && <Alert severity="info">Dual control is on: this change will be proposed, not applied.</Alert>}
    </FormDialog>
  )
}
