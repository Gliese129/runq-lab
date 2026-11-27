/** When an open draft is discarded, in the words the page uses: hours while
 *  under two days, then days; null for a draft kept until discarded. */
export function draftExpiry(expiresAt: number | undefined, now: number): { key: 'hours' | 'days'; n: number } | null {
  if (!expiresAt) return null
  const left = Math.max(0, expiresAt - now)
  const hours = Math.max(1, Math.round(left / 3600))
  return hours < 48 ? { key: 'hours', n: hours } : { key: 'days', n: Math.round(left / 86400) }
}

/** The keep choices the draft page offers (what `runq draft expire` takes). */
export const KEEP_CHOICES = ['1d', '3d', '7d', 'never'] as const
