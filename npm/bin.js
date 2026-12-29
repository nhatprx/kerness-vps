#!/usr/bin/env node
import { main } from './launcher.js'

try {
  process.exitCode = await main(process.argv.slice(2))
} catch (err) {
  console.error(`\n  ${err.message}\n`)
  process.exitCode = 1
}
