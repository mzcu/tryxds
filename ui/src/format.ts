export const rps = (v: number) => `${v.toFixed(1)}/s`
export const percent = (v: number) => `${(v * 100).toFixed(v > 0 && v < 0.1 ? 1 : 0)}%`
export const ms = (v: number | null) => (v === null ? '–' : `${Math.round(v)} ms`)

// Below this share of failures an instance or call still counts as healthy.
export const failing = (errorRate: number) => errorRate >= 0.01

export const time = (iso: string) =>
  new Date(iso).toLocaleTimeString('en-GB', {
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
    fractionalSecondDigits: 3,
  })
