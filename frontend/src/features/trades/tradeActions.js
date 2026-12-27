import { canManageColony, hasRole, isSuperAdmin } from '../../auth/permissions'

// Which actions the server would allow on this colony's record; mirrors
// service.AcceptTrade, service.CancelTrade and service.ProposeForceRefund.
// buyer is only needed for a super admin, who cannot sign for a user with a device.
export function tradeActions(user, t, buyer) {
  const superAdmin = isSuperAdmin(user)
  const trader = superAdmin || hasRole(user, 'trader')
  return {
    accept: hasRole(user, 'trader') && t.status === 'received' && t.buyer_user_id === user?.id,
    withdraw: trader && t.status === 'offered' && (t.seller_user_id === user?.id || superAdmin),
    // An expired offer keeps its goods locked, see service.CancelTrade.
    release: trader && t.status === 'expired' && !!t.goods_locked && (t.seller_user_id === user?.id || superAdmin),
    requestRefund: trader && t.status === 'accepted' && (t.buyer_user_id === user?.id || (superAdmin && !buyer?.signs_on_device)),
    forceRefund: t.status === 'accepted' && !t.force_refunded_at && canManageColony(user, t.colony_id),
  }
}
