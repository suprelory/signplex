import { readFile, readdir } from 'node:fs/promises'
import { fileURLToPath } from 'node:url'
import { join } from 'node:path'
import postcss from 'postcss'

const src = fileURLToPath(new URL('../src/', import.meta.url))
const invalid = []
const size = /^var\(--text-(?:xs|ui|sm|base|lg|xl|2xl)\)$/
const weight = /^var\(--font-weight-(?:normal|medium|semibold|bold)\)$/
const radius = /^(?:var\(--(?:(?:detail|input|control|dialog|round)-)?radius\)|0|inherit)$/
const colorLiteral = /#[\da-f]{3,8}\b|\b(?:rgba?|hsla?|hwb|lab|lch|oklab|oklch|color)\(/i
const semanticColor = /^(?:var\(--[\w-]+\)|currentColor|transparent|inherit|none)$/i

for (const file of await readdir(src, { recursive: true })) {
  if (file === 'theme.css') continue
  if (!/\.(?:css|tsx)$/.test(file)) continue
  const source = await readFile(join(src, file), 'utf8')
  if (file.endsWith('.css')) {
    postcss.parse(source, { from: file }).walkDecls(({ prop, value, parent, source: location }) => {
      const descriptor = parent.type === 'atrule' && parent.name === 'font-face'
      const literalColor = colorLiteral.test(value) || (/^(?:color|.*-color|fill|stroke)$/.test(prop) && !semanticColor.test(value))
        || (prop === 'background' && /^[a-z]+$/i.test(value) && !semanticColor.test(value))
      if (literalColor || (prop === 'font-size' && !size.test(value)) ||
          (prop === 'font-weight' && !(descriptor ? value === '400 700' : weight.test(value))) ||
          (/^border(?:-[a-z]+)*-radius$/.test(prop) && !value.split(/\s+/).every(v => radius.test(v)))) {
        invalid.push(file + ':' + location.start.line + ' ' + prop + ': ' + value)
      }
    })
  } else {
    const arbitrary = /\b(?:font|rounded(?:-[\w]+)?)-\[\d|\btext-\[(?:\d|#|(?:rgb|hsl))|\b(?:bg|text|border|fill|stroke|ring)-(?:\[#|white\b|black\b|(?:red|green|blue|gray|slate|zinc|violet|purple|amber|orange)-\d+\b)|\bfont-(?:thin|extralight|light|extrabold|black)\b/g
    for (const [i, line] of source.split('\n').entries()) {
      for (const [match] of line.matchAll(arbitrary)) invalid.push(file + ':' + (i + 1) + ' ' + match)
    }
  }
}
if (invalid.length) {
  console.error('Use the shared theme tokens:\n' + invalid.join('\n'))
  process.exitCode = 1
}
