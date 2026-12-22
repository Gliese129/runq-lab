import { describe, expect, it } from 'vitest'
import { alignNumbers, errorText, plainPct, shortNumber, unitText } from './numText'

describe('shortNumber', () => {
  it('cuts to five significant digits and leaves shorter ones alone', () => {
    expect(shortNumber('11.666666666666667')).toBe('11.667')
    expect(shortNumber('90.625')).toBe('90.625')
    expect(shortNumber('0.09166666666666666')).toBe('0.091667')
    expect(shortNumber('0.000001')).toBe('0.000001')
    expect(shortNumber('-2.718281828')).toBe('-2.7183')
  })
  it('never rounds the integer part', () => {
    expect(shortNumber('12345678')).toBe('12345678')
    expect(shortNumber('12345.678')).toBe('12346')
  })
})

describe('units and errors', () => {
  it('moves the point instead of multiplying', () => {
    expect(plainPct(0.5598)).toBe('55.98')
    expect(plainPct(1)).toBe('100')
    expect(plainPct(-0.005)).toBe('-0.5')
    expect(plainPct(0)).toBe('0')
    expect(unitText(0.725, 'pct')).toBe('72.5%')
  })
  it('gives an error two significant digits', () => {
    expect(errorText(0.061888, 'pct')).toBe('6.2%')
    expect(errorText(0.39141, 'pct')).toBe('39%')
    expect(errorText(0.0996)).toBe('0.10')
    expect(errorText(0)).toBe('0')
  })
})

const mains = (...args: Parameters<typeof alignNumbers>) => alignNumbers(...args).map((n) => n && n.main)

describe('alignNumbers', () => {
  it('gives a column one number of decimals, so points and right edges line up', () => {
    expect(mains(['12.5%', '--', '11.666666666666667%', '9.166666666666666%'])).toEqual(['12.500%', null, '11.667%', '9.167%'])
    expect(mains(['90.625%', '87.5%', '85%'])).toEqual(['90.625%', '87.500%', '85.000%'])
    expect(mains(['1200', '35'])).toEqual(['1200', '35'])
  })
  it('only says a value was cut when digits were lost', () => {
    expect(alignNumbers(['12.5%', '11.666666666666667%']).map((n) => n!.cut)).toEqual([false, true])
  })
  it('lets each metric have its own decimals', () => {
    expect(mains(['12.5%', '9.166666666666666%', '100%', '56.89311000904526%'], false, ['acc', 'acc', 'frac', 'frac']))
      .toEqual(['12.500%', '9.167%', '100.00%', '56.89%'])
  })
  it('keeps small values when the scales are far apart', () => {
    expect(mains(['0.5', '0.000001'])).toEqual(['0.5', '0.000001'])
    expect(mains(['12345', '0.25'])).toEqual(['12345', '0.25'])
    expect(mains(['0', '0.5'])).toEqual(['0.0', '0.5'])
  })
  it('ends the errors at one edge and leaves room where there is none', () => {
    const [a, b, c] = alignNumbers(['90.625% ± 3.4%', '85% ± 14%', '12.5%'])
    expect([a!.err, a!.errGap]).toEqual(['± 3.4%', 0])
    expect([b!.err, b!.errGap]).toEqual(['± 14%', 1])
    expect([c!.err, c!.errGap]).toEqual(['', 6])
  })
  it('makes every cell as wide as the widest, so the column can be centred', () => {
    const cells = alignNumbers(['9.5% ± 14%', '100% ± 3.4%', '12.5%']).map((n) => n!)
    expect(new Set(cells.map((n) => n.lead + n.main.length + n.errGap + n.err.length)).size).toBe(1)
    expect(cells.map((n) => n.lead)).toEqual([2, 0, 1])
  })
  it('cuts long digits unless the column has its own format', () => {
    expect(alignNumbers(['0.433333333333 ± 0.0577350269'])[0]).toMatchObject({ main: '0.43333', err: '± 0.058', cut: true })
    expect(alignNumbers(['0.12345678'], true)[0]).toMatchObject({ main: '0.12345678', cut: false })
  })
  it('leaves what is not a plain number', () => {
    expect(alignNumbers(['1.0e-6', '1h 2m', 'running'])).toEqual([null, null, null])
  })
})
