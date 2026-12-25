/** Without case and accents, as the server compares names. */
const simplify = (text: string) =>
  text
    .normalize("NFKD")
    .toLowerCase()
    .replace(/[\u0300-\u036f]/g, "")

/** The parts of a name, and whether a search for `text` matched them. */
function split(name: string, text: string) {
  const letters = [...name]
  let simple = ""
  const from: number[] = [] // which letter of the name each one of `simple` is from
  letters.forEach((letter, i) => {
    for (const unit of simplify(letter).split("")) {
      simple += unit
      from.push(i)
    }
  })

  const matched = new Set<number>()
  for (const word of simplify(text).split(/\s+/).filter(Boolean)) {
    let at = simple.indexOf(word)
    // Rather where a word starts, if it is there too.
    for (let i = at; i >= 0; i = simple.indexOf(word, i + 1)) {
      if (i === 0 || /[^\p{L}\p{N}]/u.test(simple[i - 1])) {
        at = i
        break
      }
    }
    if (at < 0) continue
    // Up to the next letter, so an accent of its own stays with the one before it.
    const end = from[at + word.length] ?? letters.length
    for (let i = from[at]; i < Math.max(end, from[at] + 1); i++) matched.add(i)
  }

  const parts: { text: string; matched: boolean }[] = []
  letters.forEach((letter, i) => {
    const last = parts.at(-1)
    if (last?.matched === matched.has(i)) last.text += letter
    else parts.push({ text: letter, matched: matched.has(i) })
  })
  return parts
}

/** A name with the parts marked that a search for `text` found. */
export function MatchedName({ name, text }: { name: string; text: string }) {
  return split(name, text).map((part, i) =>
    part.matched ? (
      <mark key={i} className="bg-transparent font-semibold text-primary">
        {part.text}
      </mark>
    ) : (
      part.text
    )
  )
}
