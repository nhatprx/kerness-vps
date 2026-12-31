import { expect, test } from 'vitest'
import { parseEnv } from '../src/pages/env.ts'

const read = (text: string) => Object.fromEntries(parseEnv(text).map(({ name, value }) => [name, value]))

test('what a .env file says is read as the programs read it', () => {
  expect(read(`# Database
DATABASE_URL=postgres://a:b@host/db?x=1#top
  export TOKEN = abc   # for the API

EMPTY=
#OFF=1
QUOTED="two words # and this"
SINGLE='$HOME\\n'
LINES="one\\ntwo\\t\\"three\\""
KEY="-----BEGIN KEY-----
abc
-----END KEY-----"
TILTED=\`it's\`
not a line
1BAD=x
`)).toEqual({
    DATABASE_URL: 'postgres://a:b@host/db?x=1#top', TOKEN: 'abc', EMPTY: '', QUOTED: 'two words # and this', SINGLE: '$HOME\\n', LINES: 'one\ntwo\t"three"',
    KEY: '-----BEGIN KEY-----\nabc\n-----END KEY-----', TILTED: "it's",
  })
})

test('files of Windows, and names that come twice', () => {
  expect(parseEnv('A=1\r\nB=2\r\nA=3\r\n')).toEqual([{ name: 'A', value: '3' }, { name: 'B', value: '2' }])
  for (const text of ['', 'API_KEY', 'some words', '=x', '-A=1']) expect(parseEnv(text), text).toEqual([])
})
