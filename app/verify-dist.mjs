#!/usr/bin/env node
// Fails if any inline module script in the built MCP app HTML does not parse.
//
// The apps are single-file bundles embedded in the Go binary
// (internal/mcp/dist), so a syntax error ships silently: `vite build` exits 0,
// Go embeds the file, and the UI is dead in the MCP host. vite 8.4.2 did
// exactly that, leaving an unreplaced preload-deps placeholder
// (`void 077db…,import.meta.url`) in the bundle. Checking each script with
// `node --check` turns that into a build failure.

import { execFileSync } from 'node:child_process'
import { mkdtempSync, readFileSync, readdirSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'

const distDir = process.argv[2] ?? 'dist'
const MODULE_SCRIPT = /<script type="module"[^>]*>([\s\S]*?)<\/script>/g

const htmlFiles = readdirSync(distDir).filter((f) => f.endsWith('.html'))
if (htmlFiles.length === 0) {
  console.error(`verify-dist: no HTML files in ${distDir}`)
  process.exit(1)
}

const scratch = mkdtempSync(join(tmpdir(), 'verify-dist-'))
const failures = []
try {
  for (const file of htmlFiles) {
    const html = readFileSync(join(distDir, file), 'utf8')
    const scripts = [...html.matchAll(MODULE_SCRIPT)].map((m) => m[1])
    if (scripts.length === 0) {
      failures.push(`${file}: no inline module script found`)
      continue
    }
    scripts.forEach((source, i) => {
      const path = join(scratch, `${file}.${i}.mjs`)
      writeFileSync(path, source)
      try {
        execFileSync(process.execPath, ['--check', path], { stdio: 'pipe' })
      } catch (err) {
        const reason = String(err.stderr).split('\n').find((l) => /^\w*Error:/.test(l)) ?? 'syntax error'
        failures.push(`${file} (script ${i}): ${reason.trim()}`)
      }
    })
  }
} finally {
  rmSync(scratch, { recursive: true, force: true })
}

if (failures.length > 0) {
  for (const f of failures) console.error(`  FAIL  ${f}`)
  process.exit(1)
}
console.log(`verify-dist: ${htmlFiles.length} app bundle(s) parse`)
