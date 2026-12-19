export interface Line {
  kind: 'same' | 'added' | 'removed' | 'gap'
  text: string
}

/** Line diff based on the longest common subsequence, with unchanged stretches shortened. */
export function diffLines(before: string, after: string, context = 4): Line[] {
  const a = before.split('\n')
  const b = after.split('\n')
  // common[i][j] is the length of the longest common subsequence of a[i..] and b[j..].
  const common = Array.from({ length: a.length + 1 }, () => new Array<number>(b.length + 1).fill(0))
  for (let i = a.length - 1; i >= 0; i--) {
    for (let j = b.length - 1; j >= 0; j--) {
      common[i][j] = a[i] === b[j] ? common[i + 1][j + 1] + 1 : Math.max(common[i + 1][j], common[i][j + 1])
    }
  }
  const lines: Line[] = []
  let i = 0
  let j = 0
  while (i < a.length || j < b.length) {
    if (i < a.length && j < b.length && a[i] === b[j]) {
      lines.push({ kind: 'same', text: a[i++] })
      j++
    } else if (j === b.length || (i < a.length && common[i + 1][j] >= common[i][j + 1])) {
      lines.push({ kind: 'removed', text: a[i++] })
    } else {
      lines.push({ kind: 'added', text: b[j++] })
    }
  }

  const near = lines.map((_, n) => lines.slice(Math.max(0, n - context), n + context + 1).some((l) => l.kind !== 'same'))
  return lines.flatMap((line, n): Line[] => {
    if (near[n]) return [line]
    return n === 0 || near[n - 1] ? [{ kind: 'gap', text: '⋯' }] : []
  })
}
