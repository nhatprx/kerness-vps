import { expect, test } from 'vitest'
import { qrCode } from '../src/ui/qr.ts'

// These codes were read by another program (jsQR) when the encoder was made, as were codes of every length up to the limit.
const KNOWN: [text: string, code: string][] = [
  ['otpauth', '2hoqn 1vsxt 25o4d 25rvh 25rod 1vxvl 2hny7 191xc 1xgjd 1o00c 2ghh6 1i8kz 1pgpk 191p2 2hnyy 1vsj7 25pi9 25ovr 25nww 1vufk 2ho15'],
  ['otpauth://totp/VPS%20Control:dana?secret=JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP&issuer=VPS%20Control', '1k02qssjj 16eliads1 1cil2b1i5 1chat6mal 1cjputs9p 16bwun70h 1jz68ddhb s3oxiyo0 19kqtf5hz ypzni73v yy12x7ag s5dugjxn 1hqsmjqao zoxj52wi 12km8f6nt w4uwjdna xl8jr8qy 1hoz3yd1s vk6h6gil zim78dav 19gtqghmo 16knjojz0 16wnnb81s x2jvh7i0 1i8s4h3lg 10epw325z 16gepxp7f xfvsow7w y6hmwvxm 1ctc242vq 1dxlhqq2j 1jotu5k53 1iq85rtoe s5c8tgy8 1jzyxmdzo 16eltiot4 1cjduuarb 1cichpjm6 1chk7cvqx 16bo8kvvh 1jyt4qwxo'],
]
const asText = (code: boolean[][]) => code.map(row => BigInt(`0b1${row.map(Number).join('')}`).toString(36)).join(' ')

test.for(KNOWN)('%s', ([text, code]) => { expect(asText(qrCode(text))).toBe(code) })

test('a text that is too long is refused', () => { expect(() => qrCode('a'.repeat(214))).toThrow('too long') })
