// Controls, format and separator characters, and the letters that draw nothing
// (Hangul fillers, the blank Braille pattern), which pass for a space or nothing.
const HIDDEN = /[\p{Cc}\p{Cf}\p{Zl}\p{Zp}\u115f\u1160\u2800\u3164\uffa0]/gu

/**
 * Writes each control, invisible or text-direction character in s as a \u
 * escape, so a value on a card cannot hide text or reorder what the person
 * approving reads.
 */
export function visibleText(s: string): string {
  return s.replace(HIDDEN, (ch) => '\\u' + ch.codePointAt(0)!.toString(16).padStart(4, '0'))
}

/** visibleText for a file's text: line breaks and tabs stay, every other hidden character shows as an escape. */
export function visibleLines(s: string): string {
  return s.replace(HIDDEN, (ch) => (ch === '\n' || ch === '\t' ? ch : '\\u' + ch.codePointAt(0)!.toString(16).padStart(4, '0')))
}
