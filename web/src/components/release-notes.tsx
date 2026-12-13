import type { ReactNode } from 'react'

type Block =
  | { kind: 'heading'; level: number; text: string }
  | { kind: 'code'; text: string }
  | { kind: 'list'; ordered: boolean; items: string[] }
  | { kind: 'paragraph'; text: string }

function safeHref(raw: string): string | null {
  try {
    const parsed = new URL(raw.trim())
    if (parsed.protocol === 'https:' || parsed.protocol === 'http:') return parsed.href
  } catch {
    return null
  }
  return null
}

function renderInline(text: string): ReactNode[] {
  const nodes: ReactNode[] = []
  const token = /`([^`\n]+)`|\*\*([^*\n]+)\*\*|\[([^\]\n]+)\]\(([^)\s]+)\)|(https?:\/\/[^\s<>()]+[^\s<>().,;:!?'")\]])/g
  let cursor = 0
  let key = 0

  for (const match of text.matchAll(token)) {
    const index = match.index ?? 0
    if (index > cursor) nodes.push(text.slice(cursor, index))

    const [, code, bold, linkLabel, linkTarget, bareURL] = match
    if (code !== undefined) {
      nodes.push(<code key={key++}>{code}</code>)
    } else if (bold !== undefined) {
      nodes.push(<strong key={key++}>{bold}</strong>)
    } else if (linkLabel !== undefined && linkTarget !== undefined) {
      const href = safeHref(linkTarget)
      if (href) {
        nodes.push(
          <a key={key++} href={href} target="_blank" rel="noopener noreferrer" className="update-note-link">
            {linkLabel}
          </a>,
        )
      } else {
        nodes.push(linkLabel)
      }
    } else if (bareURL !== undefined) {
      const href = safeHref(bareURL)
      if (href) {
        nodes.push(
          <a key={key++} href={href} target="_blank" rel="noopener noreferrer" className="update-note-link">
            {bareURL}
          </a>,
        )
      } else {
        nodes.push(bareURL)
      }
    }
    cursor = index + match[0].length
  }

  if (cursor < text.length) nodes.push(text.slice(cursor))
  return nodes
}

export function parseReleaseBlocks(markdown: string): Block[] {
  const lines = markdown.replace(/\r\n?/g, '\n').split('\n')
  const blocks: Block[] = []
  let i = 0

  while (i < lines.length) {
    const line = lines[i]
    const trimmed = line.trim()
    if (!trimmed) {
      i++
      continue
    }

    if (trimmed.startsWith('```')) {
      const codeLines: string[] = []
      i++
      while (i < lines.length && !lines[i].trim().startsWith('```')) {
        codeLines.push(lines[i])
        i++
      }
      if (i < lines.length) i++
      blocks.push({ kind: 'code', text: codeLines.join('\n') })
      continue
    }

    const heading = /^(#{1,4})\s+(.+)$/.exec(trimmed)
    if (heading) {
      blocks.push({ kind: 'heading', level: heading[1].length, text: heading[2].trim() })
      i++
      continue
    }

    if (/^[-*+]\s+/.test(trimmed)) {
      const items: string[] = []
      while (i < lines.length && /^[-*+]\s+/.test(lines[i].trim())) {
        items.push(lines[i].trim().replace(/^[-*+]\s+/, ''))
        i++
      }
      blocks.push({ kind: 'list', ordered: false, items })
      continue
    }

    if (/^\d+\.\s+/.test(trimmed)) {
      const items: string[] = []
      while (i < lines.length && /^\d+\.\s+/.test(lines[i].trim())) {
        items.push(lines[i].trim().replace(/^\d+\.\s+/, ''))
        i++
      }
      blocks.push({ kind: 'list', ordered: true, items })
      continue
    }

    const paragraph: string[] = [trimmed]
    i++
    while (i < lines.length) {
      const next = lines[i].trim()
      if (!next || next.startsWith('```') || /^(#{1,4})\s+/.test(next) || /^[-*+]\s+/.test(next) || /^\d+\.\s+/.test(next)) {
        break
      }
      paragraph.push(next)
      i++
    }
    blocks.push({ kind: 'paragraph', text: paragraph.join(' ') })
  }

  return blocks
}

export function ReleaseNotes({ content }: { content: string }) {
  const blocks = parseReleaseBlocks(content)
  if (blocks.length === 0) return null

  return (
    <div className="update-notes">
      {blocks.map((block, idx) => {
        switch (block.kind) {
          case 'heading':
            return block.level <= 2 ? (
              <h3 key={idx}>{renderInline(block.text)}</h3>
            ) : (
              <h4 key={idx}>{renderInline(block.text)}</h4>
            )
          case 'code':
            return (
              <pre key={idx}>
                <code>{block.text}</code>
              </pre>
            )
          case 'list': {
            const ListTag = block.ordered ? 'ol' : 'ul'
            return (
              <ListTag key={idx}>
                {block.items.map((item, itemIdx) => (
                  <li key={itemIdx}>{renderInline(item)}</li>
                ))}
              </ListTag>
            )
          }
          case 'paragraph':
            return <p key={idx}>{renderInline(block.text)}</p>
        }
      })}
    </div>
  )
}
