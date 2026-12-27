import { useState } from 'react'
import { Alert, Box, Button, Checkbox, FormControlLabel, MenuItem, Radio, RadioGroup, Switch, Table, TableBody, TableCell, TableHead, TableRow, TextField, Typography } from '@mui/material'
import ContentCopyOutlined from '@mui/icons-material/ContentCopyOutlined'
import { api } from '../../api/endpoints'
import { useAction, useColonies } from '../../api/queries'
import FormDialog from '../../components/FormDialog'
import { useNotify } from '../../components/Notifications'
import { fontMono } from '../../app/theme'
import { cardOf, parseCard, peerName } from '../../lib/card'
import { STATEMENT, parseLimit, peerCredit, statementRows } from '../../lib/credit'
import { formatAmount, formatDateTime } from '../../lib/format'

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
  const candidates = (colonies.data ?? []).filter((c) => c.id !== colony.id && colony.trusted_colonies?.[c.id] !== c.public_key)
  const [choice, setChoice] = useState('')
  const [text, setText] = useState('')
  const [compared, setCompared] = useState(false)
  const [limitText, setLimitText] = useState('')
  const byCard = choice === OTHER
  const { card, error: cardError } = parseCard(text)
  const known = colony.trusted_colonies ?? {}
  const replaces = byCard ? !!card && !!known[card.id] && known[card.id] !== card.public_key : !!known[choice]
  const newLink = !known[byCard ? card?.id : choice]
  const limit = parseLimit(limitText)
  const body = { ...(byCard ? { card } : { peer_colony_id: choice }), ...(replaces && { replace_key: true }), ...(newLink && { credit_limit: limit }) }
  const trust = useAction(() => api.trustPeer(colony.id, body), {
    onSuccess: (view) => {
      const waits = newLink && view?.credit_limits?.[byCard ? card.id : choice] !== limit
      if (replaces) notify.success('New key saved. Export a relay bundle to tell the peer.')
      else notify.success(waits ? 'Trust link saved. A second administrator must approve the credit limit.' : 'Trust link saved.')
      onClose()
    },
  })
  return (
    <FormDialog
      open
      onClose={onClose}
      title={`Trust a peer of ${colony.name}`}
      description="The colony will accept messages signed by the peer's key. Trust is one-directional: the peer must also trust this colony before they can trade."
      submitLabel={replaces ? 'Replace key' : 'Trust colony'}
      onSubmit={() => trust.mutate()}
      pending={trust.isPending}
      error={trust.error}
      disabled={(byCard ? !card || !compared : !choice) || (newLink && limit === null)}
      maxWidth="sm"
    >
      <TextField select label="Peer colony" value={choice} onChange={(e) => setChoice(e.target.value)}>
        {candidates.map((c) => (
          <MenuItem key={c.id} value={c.id}>
            {c.name}
            {known[c.id] && ' (new key)'}
          </MenuItem>
        ))}
        <MenuItem value={OTHER}>A colony on another server…</MenuItem>
      </TextField>
      {newLink && <LimitField value={limitText} onChange={setLimitText} />}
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
            {replaces && 'This colony is trusted already, with another key. Its new key will replace that one. '}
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

const LimitField = ({ value, onChange, ...props }) => (
  <TextField
    label="Credit limit"
    value={value}
    onChange={(e) => onChange(e.target.value)}
    error={value.trim() !== '' && parseLimit(value) === null}
    helperText="The most the peer may owe this colony, after offsetting mutual debts. 0 means no credit."
    slotProps={{ htmlInput: { inputMode: 'numeric' } }}
    {...props}
  />
)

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
  const [stolen, setStolen] = useState(false)
  const peers = Object.keys(colony.trusted_colonies ?? {})
    .filter((p) => p !== colony.id)
    .map((p) => ({ id: p, name: peerName(colony, p, colonies.data) }))
  const revoke = useAction(() => api.revokeTrust(colony.id, { peer_colony_id: peer, key_stolen: stolen }), {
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
      <FormControlLabel
        control={<Checkbox checked={stolen} onChange={(e) => setStolen(e.target.checked)} />}
        label="The peer's key was stolen"
      />
      {stolen && (
        <Alert severity="warning">Nothing more is accepted from the peer, not even for trades in progress, until you trust its new card.</Alert>
      )}
    </FormDialog>
  )
}

// ReplaceKeyDialog gives the colony a new signing key, or finishes doing so.
export function ReplaceKeyDialog({ colony, onClose }) {
  const notify = useNotify()
  const colonies = useColonies()
  const waiting = colony.old_key_peers ?? []
  const [choice, setChoice] = useState(waiting.length ? 'retire' : 'routine')
  const run = useAction(() => (choice === 'retire' ? api.retireOldKey(colony.id) : api.replaceColonyKey(colony.id, choice === 'stolen')), {
    onSuccess: () => {
      notify.success(
        choice === 'routine' ? 'New key created. Export relay bundles to announce it to the peers.' : 'The old key is no longer used. Send the new colony card to the peers.',
      )
      onClose()
    },
  })
  return (
    <FormDialog
      open
      onClose={onClose}
      title={`Signing key · ${colony.name}`}
      description="The colony signs all its messages with this key. An administrator of each peer must confirm a new one."
      submitLabel={choice === 'retire' ? 'Stop using the old key' : 'Create new key'}
      submitColor={choice === 'routine' ? 'primary' : 'error'}
      onSubmit={() => run.mutate()}
      pending={run.isPending}
      error={run.error}
      maxWidth="sm"
    >
      {waiting.length > 0 && (
        <Alert severity="info">
          The key was replaced. These peers have not confirmed the new one, so the old one is still used for them:{' '}
          {waiting.map((p) => peerName(colony, p, colonies.data)).join(', ')}. Fingerprint of the new key, to compare with them:
          <Fingerprint value={colony.fingerprint} />
        </Alert>
      )}
      <RadioGroup value={choice} onChange={(e) => setChoice(e.target.value)}>
        {waiting.length > 0 ? (
          <FormControlLabel value="retire" control={<Radio />} label="Stop using the old key now" />
        ) : (
          <FormControlLabel value="routine" control={<Radio />} label="Routine replacement: trading continues while peers confirm" />
        )}
        <FormControlLabel value="stolen" control={<Radio />} label="The key may be stolen: create a new one and never use the old one again" />
      </RadioGroup>
      {choice !== 'routine' && (
        <Alert severity="warning">
          Peers that have not confirmed the new key refuse this colony&apos;s messages until they trust its new card.
          {choice === 'stolen' && ' Tell every peer at once: until then, a thief can still pose as this colony.'}
        </Alert>
      )}
    </FormDialog>
  )
}

// ConfirmPeerKeyDialog accepts the new key that a peer announced.
export function ConfirmPeerKeyDialog({ colony, card, onClose }) {
  const notify = useNotify()
  const [compared, setCompared] = useState(false)
  const confirm = useAction(() => api.confirmPeerKey(colony.id, card.id, card.fingerprint), {
    onSuccess: () => {
      notify.success('New key confirmed. Export a relay bundle to tell the peer.')
      onClose()
    },
  })
  return (
    <FormDialog
      open
      onClose={onClose}
      title={`New key of ${card.name}`}
      description={`${card.name} announced a new signing key to ${colony.name}. Trading continues with the old key until you confirm.`}
      submitLabel="Confirm new key"
      onSubmit={() => confirm.mutate()}
      pending={confirm.isPending}
      error={confirm.error}
      disabled={!compared}
      maxWidth="sm"
    >
      <Alert severity="warning">
        Whoever stole the old key could have sent this. Compare the fingerprint with {card.name}&apos;s administrator over a different channel:
        <Fingerprint value={card.fingerprint} />
        If it differs, do not confirm: revoke the trust and mark the key as stolen.
      </Alert>
      <FormControlLabel
        control={<Checkbox checked={compared} onChange={(e) => setCompared(e.target.checked)} />}
        label="I compared the fingerprint and it matches"
      />
    </FormDialog>
  )
}

export function CreditLimitDialog({ colony, onClose }) {
  const notify = useNotify()
  const colonies = useColonies()
  const peers = peerCredit(colony).filter((p) => p.trusted)
  const [peerId, setPeerId] = useState(peers.length === 1 ? peers[0].id : '')
  const peer = peers.find((p) => p.id === peerId)
  const [text, setText] = useState('')
  const limit = parseLimit(text)
  const raises = !!peer && peer.limit !== null && limit !== null && limit > peer.limit
  const save = useAction(() => api.setCreditLimit(colony.id, peerId, limit), {
    onSuccess: (res) => {
      notify.success(res.status === 202 ? 'Higher limit proposed; a second administrator must approve.' : 'Credit limit saved.')
      onClose()
    },
  })
  return (
    <FormDialog
      open
      onClose={onClose}
      title={`Credit limits · ${colony.name}`}
      description="When a peer buys here, this colony credits the seller and the peer owes the amount. Once the limit is reached, further payments are refunded."
      submitLabel="Save limit"
      onSubmit={() => save.mutate()}
      pending={save.isPending}
      error={save.error}
      disabled={!peer || limit === null || limit === peer.limit}
      maxWidth="sm"
    >
      <TextField select label="Peer colony" value={peerId} onChange={(e) => setPeerId(e.target.value)}>
        {peers.map((p) => (
          <MenuItem key={p.id} value={p.id}>
            {peerName(colony, p.id, colonies.data)}
          </MenuItem>
        ))}
      </TextField>
      {peer && (
        <Alert severity={peer.limit === null ? 'warning' : 'info'}>
          {peer.position < 0 ? `This colony owes the peer ${formatAmount(-peer.position)}.` : `The peer owes ${formatAmount(peer.position)}.`}{' '}
          {peer.limit === null ? 'No limit is set, so the peer can buy without bound.' : `The limit is ${formatAmount(peer.limit)}.`}
        </Alert>
      )}
      <LimitField value={text} onChange={setText} label="New credit limit" />
      {peer && limit !== null && limit < peer.position && (
        <Alert severity="info">The peer owes more than this already. Existing trades stay; new payments are refunded.</Alert>
      )}
      {raises && colony.require_dual_control && <Alert severity="info">Dual control is on: a higher limit will be proposed, not applied.</Alert>}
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
        label="Require dual control for mints, refunds, higher credit limits and policy changes"
      />
      {colony.require_dual_control && <Alert severity="info">Dual control is on: this change will be proposed, not applied.</Alert>}
    </FormDialog>
  )
}

function Statement({ statement }) {
  if (!statement) return <Typography variant="body2" color="text.secondary">The peer has not sent a statement yet.</Typography>
  const cell = (t) => `${formatAmount(t.sum)} (${t.count})`
  return (
    <Box>
      <Alert severity={{ agrees: 'success', differs: 'error' }[statement.result] ?? 'info'}>{STATEMENT[statement.result]?.text}</Alert>
      <Table size="small" sx={{ mt: 1 }}>
        <TableHead>
          <TableRow>
            <TableCell>Total (number)</TableCell>
            <TableCell align="right">Our records</TableCell>
            <TableCell align="right">Their statement</TableCell>
          </TableRow>
        </TableHead>
        <TableBody>
          {statementRows(statement).map((r) => (
            <TableRow key={r.label}>
              <TableCell>{r.label}</TableCell>
              <TableCell align="right">{cell(r.ours)}</TableCell>
              <TableCell align="right" sx={r.same ? undefined : { fontWeight: 700 }}>
                {cell(r.theirs)}
              </TableCell>
            </TableRow>
          ))}
        </TableBody>
      </Table>
      <Typography variant="caption" color="text.secondary">
        Stated {formatDateTime(statement.stated_at)}.{' '}
        {statement.credit_limit != null && `The peer lets this colony owe up to ${formatAmount(statement.credit_limit)}.`}
      </Typography>
    </Box>
  )
}

export function PaymentsDialog({ colony, onClose }) {
  const notify = useNotify()
  const colonies = useColonies()
  const peers = peerCredit(colony)
  const [peerId, setPeerId] = useState(peers.length === 1 ? peers[0].id : '')
  const peer = peers.find((p) => p.id === peerId)
  const [amountText, setAmountText] = useState('')
  const [kind, setKind] = useState('paid')
  const [reference, setReference] = useState('')
  const amount = parseLimit(amountText)
  const owed = peer?.position ?? 0
  const record = useAction(() => api.recordPayment(colony.id, { peer_colony_id: peerId, amount, kind, reference: reference.trim() }), {
    onSuccess: (res) => {
      notify.success(res.status === 202 ? 'Payment proposed; a second administrator must approve.' : 'Payment recorded. Export a relay bundle to tell the peer.')
      onClose()
    },
  })
  const state = useAction(() => api.sendStatement(colony.id, peerId), {
    onSuccess: () => notify.success('Statement ready. Export a relay bundle to send it.'),
  })
  return (
    <FormDialog
      open
      onClose={onClose}
      title={`Payments and statements · ${colony.name}`}
      description="Debts are paid outside this platform. The colony that is owed records the payment, and its peer is told."
      submitLabel="Record payment"
      onSubmit={() => record.mutate()}
      pending={record.isPending}
      error={record.error ?? state.error}
      disabled={!peer || !amount || amount > owed || !reference.trim()}
      maxWidth="sm"
    >
      <TextField select label="Peer colony" value={peerId} onChange={(e) => setPeerId(e.target.value)}>
        {peers.map((p) => (
          <MenuItem key={p.id} value={p.id}>
            {peerName(colony, p.id, colonies.data)}
          </MenuItem>
        ))}
      </TextField>
      {peer && (
        <>
          <Statement statement={colony.statements?.[peer.id]} />
          <Button variant="outlined" onClick={() => state.mutate()} disabled={state.isPending} sx={{ alignSelf: 'flex-start' }}>
            Send our statement
          </Button>
          {owed <= 0 ? (
            <Alert severity="info">
              {owed < 0 ? `This colony owes the peer ${formatAmount(-owed)}. The peer records what you pay.` : 'Nobody owes anything.'}
            </Alert>
          ) : (
            <>
              <TextField
                label="Amount paid"
                value={amountText}
                onChange={(e) => setAmountText(e.target.value)}
                error={amount !== null && amount > owed}
                helperText={`The peer owes ${formatAmount(owed)}.`}
              />
              <TextField select label="Kind" value={kind} onChange={(e) => setKind(e.target.value)}>
                <MenuItem value="paid">Paid outside the platform</MenuItem>
                <MenuItem value="forgiven">Forgiven</MenuItem>
              </TextField>
              <TextField
                label="Reference"
                value={reference}
                onChange={(e) => setReference(e.target.value)}
                slotProps={{ htmlInput: { maxLength: 200 } }}
                helperText="For example the shipment. The peer sees this."
              />
              {colony.require_dual_control && <Alert severity="info">Dual control is on: the payment will be proposed, not recorded.</Alert>}
            </>
          )}
        </>
      )}
    </FormDialog>
  )
}
