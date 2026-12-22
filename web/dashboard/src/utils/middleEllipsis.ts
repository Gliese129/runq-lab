/** Shorten a long name in the middle: similar project names usually differ
 *  at the end ("…-qwen3-8b" vs "…-qwen3-8b-resume-ar9094"), which an
 *  end ellipsis would cut off. */
export function middleEllipsis(name: string, max = 22): string {
  if (name.length <= max) return name
  const head = Math.max(4, Math.floor((max - 1) * 0.4))
  const tail = max - 1 - head
  return name.slice(0, head) + '…' + name.slice(name.length - tail)
}

const ruler = typeof document === 'undefined' ? null : document.createElement('canvas').getContext?.('2d') ?? null

/** The same, cut to a width: as much of the name as fits `px` in `font`
 *  (estimated where nothing can be measured). */
export function fitMiddle(name: string, px: number, font: string): string {
  const width = (s: string) => {
    if (!ruler) return s.length * 7.4
    if (ruler.font !== font) ruler.font = font
    return ruler.measureText(s).width
  }
  if (width(name) <= px) return name
  let lo = 6, hi = name.length - 1
  while (lo < hi) {
    const mid = Math.ceil((lo + hi) / 2)
    if (width(middleEllipsis(name, mid)) <= px) lo = mid
    else hi = mid - 1
  }
  return middleEllipsis(name, lo)
}
