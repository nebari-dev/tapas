// Controls, format and separator characters, and those that draw nothing (all
// that Unicode lets a font ignore, the blank Braille pattern, the object
// character, blank signs), which pass for a space or nothing. An emoji's or a
// keycap's own variation selector stays.
const HIDDEN =
  /(?<![\p{Extended_Pictographic}0-9#*])[\ufe0e\ufe0f]|(?![\ufe0e\ufe0f])[\p{Cc}\p{Cf}\p{Zl}\p{Zp}\p{Default_Ignorable_Code_Point}\u2800\ufffc\u{13441}\u{13442}\u{16fe4}\u{1d159}]/gu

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
