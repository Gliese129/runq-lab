export const TABS = ['log', 'curves', 'files', 'params'] as const
export type RunTab = (typeof TABS)[number]
/** ?tab= in the URL; anything else is the log. */
export const tabOf = (q: unknown): RunTab => TABS.find((k) => k === q) ?? 'log'
