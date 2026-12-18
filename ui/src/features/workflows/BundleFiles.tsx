import { FileText } from 'lucide-react'
import { useState } from 'react'
import { visibleLines, visibleText } from '../../lib/visibleText'
import { formatSize } from '../../lib/files'
import type { BundleFile } from './api'

/**
 * Every file of a bundle, each opened in place to read it. A file the
 * server sent no text for (a binary, or one too large) says so. Names and
 * text go through visibleText, so a hidden character in a colleague's file
 * shows instead of hiding what the code does.
 */
export function BundleFiles({ files, label = 'Files in this version' }: { files: BundleFile[]; label?: string }) {
  const [open, setOpen] = useState<string | null>(null)
  return (
    <ul className="bundle-files plain" aria-label={label}>
      {files.map((f) => {
        const shown = open === f.path
        return (
          <li key={f.path}>
            <button type="button" className="bundle-file" aria-expanded={shown} aria-label={visibleText(f.path)} onClick={() => setOpen(shown ? null : f.path)}>
              <FileText size={14} aria-hidden="true" />
              <code>{visibleText(f.path)}</code>
              <span className="muted small">{formatSize(f.size)}</span>
            </button>
            {shown &&
              (f.text !== undefined ? (
                <pre className="evidence bundle-text">{visibleLines(f.text)}</pre>
              ) : (
                <p className="muted small">Its contents are not shown here: it is not text, or too large to show. SHA-256 {f.sha256.replace(/^sha256:/, '')}</p>
              ))}
          </li>
        )
      })}
    </ul>
  )
}
