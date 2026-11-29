import assert from 'node:assert/strict'
import { existsSync, mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import { join } from 'node:path'

const [operation, ref, directory] = process.argv.slice(2)
if (!['prepare', 'check'].includes(operation) || !ref || !directory) {
  throw new Error('Usage: node release-docs.mjs <prepare|check> <git-ref> <directory>')
}

const repository = process.env.GITHUB_REPOSITORY || 'suprelory/SignPlex'
const blob = `https://github.com/${repository}/blob/${ref}/`
const source = readFileSync('README.md', 'utf8')
const rendered = source.replaceAll('](docs/', `](${blob}docs/`)
const readme = join(directory, 'README.md')

if (operation === 'prepare') {
  mkdirSync(directory, { recursive: true })
  writeFileSync(readme, rendered)
} else {
  const packaged = readFileSync(readme, 'utf8')
  assert.equal(packaged, rendered, 'Packaged README differs from the release version')
  for (const file of ['compose.yml', '.env.example']) {
    assert.deepEqual(readFileSync(join(directory, file)), readFileSync(file), file)
  }
  for (const [, target] of packaged.matchAll(/\[[^\]\n]*\]\(([^)\s]+)\)/g)) {
    const path = target.split('#')[0]
    if (path.startsWith(blob)) {
      assert.ok(existsSync(path.slice(blob.length)), `Missing repository link target: ${target}`)
    } else if (path && !/^https?:\/\//.test(path)) {
      assert.ok(existsSync(join(directory, path)), `Missing archive link target: ${target}`)
    }
  }
}
