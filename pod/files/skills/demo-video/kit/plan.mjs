// When everything in a film happens. The author gives steps, each with what
// is said and what is done on the screen; plan gives every step, action and
// spoken line its time. What is new on the screen stays for as long as it
// takes to read, and hardly longer: a pause with nothing new is a mistake,
// which plan names instead of hiding it. It knows nothing of the browser:
// make.mjs hands it how many words each element holds and how long each
// line is said.

export const FPS = 30
export const OVER = 0.4 // how much longer than needed something may stay, to keep pace with the voice
const MOVES = { show: 0.3, hide: 0.3, swap: 0.3, text: 0.3, mark: 0.3, click: 0.15 } // seconds a change takes
const TYPED = 28 // characters a second
const LOOK = 1 // a button, a mark or a short text stays this long
const PRESSED = 0.25 // after a press, before what it does
const TRAVEL = 0.65 // the pointer's way to what it presses
const SLIDE = 0.6 // one person's screen gives way to the next
const MOST = 10 // new words at once: more is a picture that stands still too long
const BREATH = 0.15 // between two lines

/** How long a text of n new words has to stay still to be read. */
export const readSeconds = (n) => Math.max(LOOK, 0.5 + 0.3 * n)

const count = (text) => String(text).split(/\s+/).filter(Boolean).length

/**
 * The film's times, in seconds, and in wrong what is badly timed, a line
 * each. words is, for each element id, {view: n}: the words it holds, which
 * are new when it appears, and the view it is in. voice[i] is how long the
 * line of step i is said, the title being step 0.
 */
export function plan(film, { words, voice }) {
  const wrong = []
  const met = new Set()
  /** The new words of an element: none the second time it is seen. */
  const wordsOf = (id) => {
    if (met.has(id)) return 0
    met.add(id)
    return Object.values(words[id] ?? {})[0] ?? 0
  }
  // One step from t: its changes, each with the time it moves and the time it
  // then stays. The voice stretches the stays, each by OVER at most.
  const lay = (t, name, changes, said) => {
    const least = changes.reduce((sum, c) => sum + c.moves + c.stays, 0)
    const late = said > 0 ? said + BREATH - least : 0
    const more = Math.min(OVER, Math.max(0, late / changes.length))
    for (const c of changes) {
      if (c.words > MOST) wrong.push(`${name}: "${c.id}" brings ${c.words} new words at once, and ${MOST} can be read without a long pause: show it in parts, take words out, or give class="quiet" to what is only scenery.`)
      c.start = t
      c.end = t + c.moves
      t = c.end + c.stays + more
    }
    const rest = late - more * changes.length
    if (rest > 0.05) {
      wrong.push(`${name}: the voice goes on for ${rest.toFixed(1)} s after everything on the screen has been read: say less, or show something more while it speaks.`)
      t += rest
    }
    return t
  }
  const title = { title: true, start: 0, voice: 0, actions: [] }
  const first = { id: 'title', moves: 0, stays: readSeconds(count(film.title.name) + count(film.title.line)), words: 0 }
  title.end = lay(0, 'the title', [first], voice[0] ?? 0)
  const steps = [title]
  let view
  film.steps.forEach((s, i) => {
    const start = steps.at(-1).end
    const step = { start, view: s.view ?? view, moves: 0, voice: start, actions: [] }
    const changes = []
    if (step.view !== view) {
      view = step.view
      step.moves = SLIDE
      const n = wordsOf(view)
      changes.push({ id: view, moves: SLIDE, stays: readSeconds(n), words: n })
    }
    for (const [kind, id, more] of s.do ?? []) {
      const c = { kind, id, moves: MOVES[kind], stays: LOOK, words: 0 }
      if (kind === 'swap') c.to = more
      if (kind === 'type' || kind === 'text') c.text = String(more)
      if (kind === 'show' || kind === 'swap' || kind === 'text') {
        c.words = kind === 'text' ? count(more) : wordsOf(c.to ?? id)
        c.stays = readSeconds(c.words)
      }
      if (kind === 'type') {
        // It is read as it is typed.
        c.moves = c.text.length / TYPED
        c.stays = Math.max(0.3, 0.5 + 0.3 * count(more) - c.moves)
      }
      if (kind === 'click') c.stays = PRESSED
      if (kind === 'hide') c.stays = 0.3
      changes.push(c)
      step.actions.push(c)
    }
    if (changes.length === 0) changes.push({ id: '', moves: 0, stays: 0, words: 0 })
    step.end = lay(start, `step ${i + 1}`, changes, voice[i + 1] ?? 0)
    // The pointer sets out while what was there before is read.
    let before = start + step.moves
    for (const c of step.actions) {
      if (c.kind === 'click') {
        c.press = c.start
        c.start = Math.max(before, c.press - TRAVEL)
      }
      before = c.end
    }
    steps.push(step)
  })
  return { total: steps.at(-1).end, steps, wrong }
}

/**
 * What is wrong with the film as written, a line each; none when it can be
 * made. views are {id, who, place, words}, words being all it shows when it
 * opens, seen before or not.
 */
export function problems(film, ids, views) {
  const out = []
  if (!film?.title?.name || !film.title.line) out.push('film({title: {name, line}}) is missing.')
  if (!Array.isArray(film?.steps) || film.steps.length === 0) return [...out, 'film({steps: [...]}) is missing or empty.']
  if (film.why === undefined) out.push('why is missing: when anything in the film is private or needs someone\'s yes, give why: the line of a step that says the reason; else why: false.')
  else if (film.why !== false && !film.steps.some((s) => s.say?.includes(film.why))) out.push('why: no step says that sentence. Say the reason in a line, and give why the same words.')
  if (!film.steps[0].view) out.push('step 1 needs a view.')
  for (const v of views) {
    if (!v.who || !v.place) out.push(`the view "${v.id}" needs data-who (the person) and data-place (where they are).`)
    if (v.words === 0) out.push(`the view "${v.id}" is empty when it opens: put on it what the person sees there.`)
  }
  film.steps.forEach((s, i) => {
    const say = (m) => out.push(`step ${i + 1}: ${m}`)
    if (s.view && !views.some((v) => v.id === s.view)) say(`there is no view "${s.view}" (a <section class="view" id="${s.view}">).`)
    for (const [kind, id, more] of s.do ?? []) {
      if (kind !== 'type' && !Object.hasOwn(MOVES, kind)) say(`"${kind}" is not an action. Use show, hide, swap, type, text, click or mark.`)
      else if (!ids.includes(id)) say(`${kind} "${id}": no element has that id.`)
      else if ((kind === 'type' || kind === 'text') && !more) say(`${kind} "${id}" needs its text.`)
      else if (kind === 'swap' && !ids.includes(more)) say(`swap "${id}": no element has the id "${more}".`)
    }
  })
  return out
}
