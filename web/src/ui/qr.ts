/** A QR code for a text of up to 213 bytes, as rows of black (true) and white. Its own small code, because no other place may see a secret. */
export function qrCode(text: string): boolean[][] {
  const bytes = new TextEncoder().encode(text)
  const version = 1 + VERSIONS.findIndex(({ total, check, blocks }, i) => bytes.length <= total - check * blocks - (i < 9 ? 2 : 3))
  if (version === 0) throw new Error('This text is too long for a QR code')
  const codes = MASKS.map((_, mask) => draw(version, codewords(bytes, version), mask))
  return codes.reduce((best, code) => (penalty(code) < penalty(best) ? code : best))
}

/** Versions 1 to 10 with error correction M: all codewords, those for checking in each block, and the blocks. */
const VERSIONS = [[26, 10, 1], [44, 16, 1], [70, 26, 1], [100, 18, 2], [134, 24, 2], [172, 16, 4], [196, 18, 4], [242, 22, 4], [292, 22, 5], [346, 26, 5]]
  .map(([total, check, blocks]) => ({ total: total!, check: check!, blocks: blocks! }))
/** The centers of the small squares, by version. */
const CENTERS = [[], [6, 18], [6, 22], [6, 26], [6, 30], [6, 34], [6, 22, 38], [6, 24, 42], [6, 26, 46], [6, 28, 50]]
const MASKS: ((x: number, y: number) => boolean)[] = [
  (x, y) => (x + y) % 2 === 0, (_, y) => y % 2 === 0, x => x % 3 === 0, (x, y) => (x + y) % 3 === 0,
  (x, y) => (Math.floor(x / 3) + Math.floor(y / 2)) % 2 === 0, (x, y) => ((x * y) % 2) + ((x * y) % 3) === 0,
  (x, y) => (((x * y) % 2) + ((x * y) % 3)) % 2 === 0, (x, y) => (((x + y) % 2) + ((x * y) % 3)) % 2 === 0,
]

/** The text with its length in front, filled up, cut into blocks, each with its check, and all of them mixed. */
function codewords(bytes: Uint8Array, version: number): number[] {
  const { total, check, blocks } = VERSIONS[version - 1]!
  const room = total - check * blocks
  const bits = [...bitsOf(4, 4), ...bitsOf(bytes.length, version < 10 ? 8 : 16), ...[...bytes].flatMap(byte => bitsOf(byte, 8))]
  bits.push(...bitsOf(0, Math.min(4, room * 8 - bits.length)))
  while (bits.length % 8) bits.push(0)
  const data = Array.from({ length: bits.length / 8 }, (_, i) => bits.slice(i * 8, i * 8 + 8).reduce((sum, bit) => sum * 2 + bit, 0))
  for (let filler = 0xec; data.length < room; filler ^= 0xec ^ 0x11) data.push(filler)

  // The last blocks are one longer when it does not divide evenly.
  const short = Math.floor(room / blocks), longer = room % blocks
  let at = 0
  const parts = Array.from({ length: blocks }, (_, i) => data.slice(at, at += short + (i >= blocks - longer ? 1 : 0)))
  return [...mix(parts), ...mix(parts.map(part => checkOf(part, check)))]
}

const bitsOf = (value: number, length: number) => Array.from({ length }, (_, i) => (value >> (length - 1 - i)) & 1)
const mix = (parts: number[][]) => Array.from({ length: Math.max(...parts.map(part => part.length)) }, (_, i) => parts.flatMap(part => part[i] ?? [])).flat()

/** Multiplies in the field of 256 numbers that QR codes use. */
function times(a: number, b: number) {
  let product = 0
  for (let i = 7; i >= 0; i--) product = (product << 1) ^ (product >> 7) * 0x11d ^ ((b >> i) & 1) * a
  return product
}

/** Reed-Solomon: what is left after dividing by the product of (x - 2^i). */
function checkOf(data: number[], length: number): number[] {
  const divisor = [...Array<number>(length - 1).fill(0), 1]
  for (let i = 0, root = 1; i < length; i++, root = times(root, 2)) {
    for (let j = 0; j < length; j++) divisor[j] = times(divisor[j]!, root) ^ (divisor[j + 1] ?? 0)
  }
  return data.reduce((rest, byte) => {
    const factor = byte ^ rest[0]!
    return divisor.map((one, i) => (rest[i + 1] ?? 0) ^ times(one, factor))
  }, Array<number>(length).fill(0))
}

function draw(version: number, words: number[], mask: number): boolean[][] {
  const size = version * 4 + 17
  /** undefined where the text goes. */
  const grid: (boolean | undefined)[][] = Array.from({ length: size }, () => Array(size))
  const set = (x: number, y: number, isBlack: boolean) => { if (x >= 0 && y >= 0 && x < size && y < size) grid[y]![x] = isBlack }

  for (let i = 0; i < size; i++) { set(6, i, i % 2 === 0); set(i, 6, i % 2 === 0) }
  /** A square of rings around its center. */
  const square = (cx: number, cy: number, radius: number, white: number[]) => {
    for (let y = -radius; y <= radius; y++) for (let x = -radius; x <= radius; x++) set(cx + x, cy + y, !white.includes(Math.max(Math.abs(x), Math.abs(y))))
  }
  for (const [x, y] of [[3, 3], [size - 4, 3], [3, size - 4]] as const) square(x, y, 4, [2, 4])
  const centers = CENTERS[version - 1]!, last = centers.length - 1
  centers.forEach((x, i) => centers.forEach((y, j) => { if (!(i + j === 0 || (i === 0 && j === last) || (i === last && j === 0))) square(x, y, 2, [1]) }))

  // Which mask it is and, in larger ones, the version: each twice, with bits that repair it. M has the number 0.
  const format = ((mask << 10) | rest(mask, 0x537, 10)) ^ 0x5412
  for (let i = 0; i < 15; i++) {
    const isBlack = ((format >> i) & 1) === 1
    set(8, i < 6 ? i : i < 8 ? i + 1 : size - 15 + i, isBlack)
    set(i < 8 ? size - 1 - i : i === 8 ? 7 : 14 - i, 8, isBlack)
  }
  set(8, size - 8, true)
  if (version >= 7) {
    const number = (version << 12) | rest(version, 0x1f25, 12)
    for (let i = 0; i < 18; i++) {
      const isBlack = ((number >> i) & 1) === 1, near = Math.floor(i / 3), far = size - 11 + (i % 3)
      set(near, far, isBlack)
      set(far, near, isBlack)
    }
  }

  // Up and down in pairs of columns from the right, around the line in column 6.
  const bits = words.flatMap(word => bitsOf(word, 8))
  let next = 0
  for (let right = size - 1, up = true; right > 0; right -= right === 8 ? 3 : 2, up = !up) {
    for (let i = 0; i < size; i++) {
      const y = up ? size - 1 - i : i
      for (const x of [right, right - 1]) if (grid[y]![x] === undefined) set(x, y, (bits[next++] === 1) !== MASKS[mask]!(x, y))
    }
  }
  return grid as boolean[][]
}

/** What is left of `value` with `length` zeros behind it, divided by a polynomial. */
function rest(value: number, divisor: number, length: number) {
  let left = value
  for (let i = 0; i < length; i++) left = (left << 1) ^ ((left >> (length - 1)) & 1) * divisor
  return left
}

/** The higher, the harder it is to read for a camera. */
function penalty(code: boolean[][]): number {
  const lines = [...code, ...code.map((_, x) => code.map(row => row[x]!))].map(line => line.map(Number).join(''))
  let points = 0
  for (const line of lines) {
    for (const [run] of line.matchAll(/0{5,}|1{5,}/g)) points += run.length - 2
    points += 40 * [...line.matchAll(/(?=10111010000|00001011101)/g)].length
  }
  for (let y = 1; y < code.length; y++) for (let x = 1; x < code.length; x++) {
    const one = code[y]![x]
    if (one === code[y]![x - 1] && one === code[y - 1]![x] && one === code[y - 1]![x - 1]) points += 3
  }
  const black = code.flat().filter(Boolean).length / code.length ** 2
  return points + 10 * Math.floor(Math.abs(black - 0.5) * 20)
}
