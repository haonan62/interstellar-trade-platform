import { Alert, Box, Divider, Drawer, IconButton, Stack, Step, StepLabel, Stepper, Typography } from '@mui/material'
import CloseOutlined from '@mui/icons-material/CloseOutlined'
import { TradeStatusChip } from '../../components/Chips'
import Mono from '../../components/Mono'
import { useTrade } from '../../api/queries'
import { TRADE_STATUS, TRADE_STEPS } from '../../lib/constants'
import { formatAmount, formatDateTime } from '../../lib/format'
import { describeItem } from '../../lib/stock'

function Field({ label, children }) {
  return (
    <Stack direction="row" spacing={2} sx={{ py: 0.75, justifyContent: 'space-between', alignItems: 'center' }}>
      <Typography variant="body2" color="text.secondary" sx={{ flexShrink: 0 }}>
        {label}
      </Typography>
      <Box sx={{ textAlign: 'right', minWidth: 0, fontSize: '0.8125rem' }}>{children}</Box>
    </Stack>
  )
}

// SignedText shows exactly what a user signed.
function SignedText({ label, signed }) {
  if (!signed) return null
  return (
    <Box component="details" sx={{ py: 0.75 }}>
      <Typography component="summary" variant="body2" color="text.secondary" sx={{ cursor: 'pointer' }}>
        {label}
      </Typography>
      <Box component="pre" sx={{ m: 0, mt: 1, p: 1.5, borderRadius: 1, bgcolor: 'action.hover', fontSize: '0.75rem', whiteSpace: 'pre-wrap', overflowWrap: 'anywhere' }}>
        {signed.text}
      </Box>
      <Field label="Key">
        <Mono value={signed.public_key} copy />
      </Field>
    </Box>
  )
}

export default function TradeDetailDrawer({ trade, onClose, actions }) {
  const signed = useTrade(trade).data
  const step = trade ? TRADE_STATUS[trade.status]?.step : undefined
  const steps = TRADE_STEPS[trade?.side] ?? []
  return (
    <Drawer anchor="right" open={!!trade} onClose={onClose} slotProps={{ paper: { sx: { width: { xs: '100%', sm: 440 } } } }}>
      {trade && (
        <Box sx={{ p: 3 }}>
          <Stack direction="row" sx={{ justifyContent: 'space-between', alignItems: 'flex-start', mb: 2 }}>
            <Box>
              <Typography variant="overline" color="text.secondary">
                Trade
              </Typography>
              <Typography variant="h5" sx={{ overflowWrap: 'anywhere' }}>{trade.goods ? describeItem(trade) : trade.asset}</Typography>
              <Box sx={{ mt: 1 }}>
                <TradeStatusChip status={trade.status} />
              </Box>
            </Box>
            <IconButton onClick={onClose} aria-label="Close">
              <CloseOutlined />
            </IconButton>
          </Stack>

          {step !== undefined ? (
            <Stepper activeStep={step + 1} orientation="vertical" sx={{ my: 2 }}>
              {steps.map((s) => (
                <Step key={s}>
                  <StepLabel>{s}</StepLabel>
                </Step>
              ))}
            </Stepper>
          ) : (
            <Typography variant="body2" color="text.secondary" sx={{ my: 2 }}>
              This trade was not completed{trade.reason ? `: ${trade.reason}` : ''}.
            </Typography>
          )}

          {trade.force_refunded_at && (
            <Alert severity="warning" sx={{ my: 2 }}>
              The buyer was repaid with newly minted money on {formatDateTime(trade.force_refunded_at)}
              {trade.status === 'accepted' ? '. The payment stays in escrow until the seller colony answers.' : '.'}
            </Alert>
          )}

          {trade.goods_locked && trade.status === 'expired' && (
            <Alert severity="info" sx={{ my: 2 }}>
              The goods stay set aside until {formatDateTime(trade.settle_by)}, because the buyer may have accepted in time.
            </Alert>
          )}

          <Divider sx={{ my: 2 }} />
          {trade.goods ? (
            <Field label="Origin of the goods">{trade.goods.origin_name || <Mono value={trade.goods.origin_colony_id} copy />}</Field>
          ) : (
            <Field label="Item">Unlisted: a description only, no colony keeps track of it</Field>
          )}
          <Field label="Record of">{trade.side === 'seller' ? trade.seller_colony_name : trade.buyer_colony_name}</Field>
          <Field label="Price">
            <strong>{formatAmount(trade.price)} credits</strong>
          </Field>
          <Field label="Seller">
            {trade.seller_name} · {trade.seller_colony_name}
          </Field>
          <Field label="Buyer">
            {trade.buyer_name} · {trade.buyer_colony_name}
          </Field>
          <Divider sx={{ my: 2 }} />
          <Field label="Created">{formatDateTime(trade.created_at)}</Field>
          {trade.expires_at && <Field label="Expires">{formatDateTime(trade.expires_at)}</Field>}
          {trade.settle_by && <Field label="Settle by">{formatDateTime(trade.settle_by)}</Field>}
          {trade.accepted_at && <Field label="Accepted">{formatDateTime(trade.accepted_at)}</Field>}
          {trade.settled_at && <Field label="Settled">{formatDateTime(trade.settled_at)}</Field>}
          {trade.completed_at && <Field label="Completed">{formatDateTime(trade.completed_at)}</Field>}
          {trade.refunded_at && <Field label="Refunded">{formatDateTime(trade.refunded_at)}</Field>}
          <Divider sx={{ my: 2 }} />
          <Field label="Trade ID">
            <Mono value={trade.id} copy />
          </Field>
          <Field label="Offer envelope">
            <Mono value={trade.offer_envelope_id} copy />
          </Field>
          <Field label="Acceptance envelope">
            <Mono value={trade.acceptance_envelope_id} copy />
          </Field>
          <Field label="Settlement envelope">
            <Mono value={trade.settlement_envelope_id} copy />
          </Field>
          <SignedText label="What the seller signed" signed={signed?.signed_offer} />
          <SignedText label="What the buyer signed" signed={signed?.signed_acceptance} />
          {actions && (
            <Stack direction="row" spacing={1} sx={{ mt: 3, flexWrap: 'wrap', rowGap: 1 }}>
              {actions}
            </Stack>
          )}
        </Box>
      )}
    </Drawer>
  )
}
