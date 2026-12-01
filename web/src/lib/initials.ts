const graphemes = new Intl.Segmenter(undefined, { granularity: 'grapheme' })

// The first letter of a text as a person sees it, a whole grapheme: "É" from "E" with a combining accent, a whole
// emoji, rather than half of either.
export function firstLetter(text: string): string {
  const [first] = graphemes.segment(text.trim())
  return first?.segment.toLocaleUpperCase() ?? ''
}

// Up to two initials for an avatar: "Ana Kovač" gives "AK".
export function initials(name: string): string {
  return name.split(/\s+/).filter(Boolean).slice(0, 2).map(firstLetter).join('')
}
