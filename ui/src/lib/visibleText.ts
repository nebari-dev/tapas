/**
 * Writes each control, invisible or text-direction character in s as a \u
 * escape, so a value on a card cannot hide text or reorder what the person
 * approving reads.
 */
export function visibleText(s: string): string {
  return s.replace(/[\p{Cc}\p{Cf}\p{Zl}\p{Zp}]/gu, (ch) => '\\u' + ch.codePointAt(0)!.toString(16).padStart(4, '0'))
}
