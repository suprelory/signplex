import assert from 'node:assert/strict'
import { fileURLToPath } from 'node:url'
import { build } from 'vite'

// Two builds that differ only in app code must reuse the dependency chunk files.
const root = fileURLToPath(new URL('..', import.meta.url))
const dependency = /^(?:vendor|vendor-react|rolldown-runtime)$/

async function chunks(marker) {
  const result = await build({
    root,
    logLevel: 'silent',
    build: { write: false },
    plugins: [{
      name: 'app-change',
      enforce: 'post',
      transform(code, id) {
        if (id.replaceAll('\\', '/').endsWith('/src/main.tsx')) return code + '\nconsole.debug(' + JSON.stringify(marker) + ')'
      },
    }],
  })
  const output = (Array.isArray(result) ? result[0] : result).output.filter(file => file.type === 'chunk')
  const dependencies = output.filter(file => dependency.test(file.name)).sort((a, b) => a.name.localeCompare(b.name))
  return {
    entry: output.find(file => file.isEntry)?.fileName,
    names: dependencies.map(file => file.name),
    files: dependencies.map(file => file.fileName),
  }
}

const first = await chunks('first build')
const second = await chunks('second build')
assert.notEqual(first.entry, second.entry, 'the app change should produce a new entry file')
assert.deepEqual(first.names, ['rolldown-runtime', 'vendor', 'vendor-react'])
assert.deepEqual(second.files, first.files, 'dependency chunks changed with app code')
console.log('Dependency chunks stay cached across app-only builds: ' + first.files.join(', '))
