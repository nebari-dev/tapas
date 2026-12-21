import { defaultRemarkPlugins } from 'streamdown'

/** A markdown syntax tree node, as much of it as lineBreaks reads. */
type Node = { type: string; value?: string; children?: Node[] }

/**
 * lineBreaks makes each newline inside a paragraph a line break, as Slack and
 * email show it. Markdown would join the lines into one, so a draft with "•"
 * bullets on their own lines read as a single line (openteams-ai/powershift#18).
 * Code is not text, so it keeps its own newlines.
 */
export function lineBreaks() {
  return (tree: Node) => {
    split(tree)
  }
}

function split(node: Node) {
  if (!node.children) return
  node.children = node.children.flatMap((child) => {
    if (child.type !== 'text' || !child.value?.includes('\n')) {
      split(child)
      return [child]
    }
    return child.value.split(/\r?\n/).flatMap((value, i): Node[] => {
      const text: Node[] = value === '' ? [] : [{ type: 'text', value }]
      return i === 0 ? text : [{ type: 'break' }, ...text]
    })
  })
}

/** The remark plugins a chat reply renders with: Streamdown's own, then lineBreaks. */
export const replyRemarkPlugins = [...Object.values(defaultRemarkPlugins), lineBreaks]
