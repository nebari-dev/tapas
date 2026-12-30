// When everything in a film happens. The author gives steps, each with what
// is said and what is done on the screen; plan gives every step, action and
// spoken line its time, so that the voice and the screen agree and every
// text stays still long enough to be read. It knows nothing of the browser:
// make.mjs hands it how many words each element holds and how long each line
// is said.

export const FPS = 30
const ACTIONS = { show: 0.35, hide: 0.3, swap: 0.35, type: 0, text: 0.3, click: 0.95, mark: 0.35 }
const TYPED = 28 // characters a second
const GAP = 0.3 // the least between two actions
const SPREAD = 2.2 // the most
const SETTLE = 0.45 // a new view fades in before anything is done or said in it
const LAST = 0.8 // the last picture stays

/** How long a text of n words has to stay still to be read. */
export const readSeconds = (n) => (n > 0 ? 0.6 + 0.35 * n : 0)

const lasts = ([kind, , text]) => (kind === 'type' ? String(text).length / TYPED : ACTIONS[kind])

/**
 * The film's times, in seconds. words is, for each element id, {view: n}: the
 * words it holds and the view it is in; an element with words 0 needs no
 * reading. voice[i] is how long the line of step i is said, the title being
 * step 0.
 */
export function plan(film, { words, voice }) {
  const steps = [{ title: true, start: 0, voice: 0.4, actions: [], end: 0 }]
  const titleWords = `${film.title.name} ${film.title.line}`.split(/\s+/).filter(Boolean).length
  steps[0].end = Math.max(0.4 + (voice[0] ?? 0) + 0.4, 0.4 + readSeconds(titleWords))
  let t = steps[0].end
  let view
  // due: when each text on the screen has been read; read: when the last has.
  let due = new Map()
  let read = t
  const wordsOf = (id) => Object.values(words[id] ?? {})[0] ?? 0
  const appears = (id, when, n = wordsOf(id)) => {
    if (n === 0) return
    read = Math.max(read, when) + readSeconds(n)
    due.set(id, read)
  }
  film.steps.forEach((s, i) => {
    const step = { start: t, view: s.view ?? view, actions: [] }
    if (step.view !== view) {
      view = step.view
      due = new Map()
      read = t
      appears(view, t + SETTLE)
      t += SETTLE
    } else t += 0.1
    step.voice = t
    const said = voice[i + 1] ?? 0
    const todo = s.do ?? []
    const busy = todo.reduce((sum, a) => sum + lasts(a), 0)
    const gap = Math.min(SPREAD, Math.max(GAP, (said - busy) / (todo.length + 0.5)))
    t += todo.length > 0 ? Math.min(gap, 0.6) : 0
    for (const a of todo) {
      const [kind, id, more] = a
      // What goes away has been read.
      if (['hide', 'swap', 'text'].includes(kind)) t = Math.max(t, due.get(id) ?? 0)
      const act = { kind, id, start: t, end: t + lasts(a) }
      if (kind === 'swap') act.to = more
      if (kind === 'type' || kind === 'text') act.text = String(more)
      step.actions.push(act)
      if (kind === 'show') appears(id, act.end)
      if (kind === 'swap') appears(more, act.end)
      if (kind === 'text') appears(id, act.end, String(more).split(/\s+/).filter(Boolean).length)
      if (kind === 'hide' || kind === 'swap') due.delete(id)
      t = act.end + gap
    }
    const done = step.actions.at(-1)?.end ?? step.voice
    const spoken = said > 0 ? step.voice + said + 0.3 : 0
    const leaves = i === film.steps.length - 1 || (film.steps[i + 1].view ?? view) !== view
    step.end = Math.max(spoken, done + GAP, leaves ? Math.max(0, ...due.values()) : 0)
    // How long the screen waits only for its text to be read.
    step.waits = Math.max(0, step.end - Math.max(spoken, done + GAP))
    if (i === film.steps.length - 1) step.end += LAST
    t = step.end
    steps.push(step)
  })
  return { total: t, steps }
}

/** What is wrong with the film as written, a line each; none when it can be made. */
export function problems(film, ids, views) {
  const out = []
  if (!film?.title?.name || !film.title.line) out.push('film({title: {name, line}}) is missing.')
  if (!Array.isArray(film?.steps) || film.steps.length === 0) return [...out, 'film({steps: [...]}) is missing or empty.']
  if (!film.steps[0].view) out.push('step 1 needs a view.')
  film.steps.forEach((s, i) => {
    const say = (m) => out.push(`step ${i + 1}: ${m}`)
    if (s.view && !views.includes(s.view)) say(`there is no view "${s.view}" (a <section class="view" id="${s.view}">).`)
    for (const [kind, id, more] of s.do ?? []) {
      if (!Object.hasOwn(ACTIONS, kind)) say(`"${kind}" is not an action. Use show, hide, swap, type, text, click or mark.`)
      else if (!ids.includes(id)) say(`${kind} "${id}": no element has that id.`)
      else if ((kind === 'type' || kind === 'text') && !more) say(`${kind} "${id}" needs its text.`)
      else if (kind === 'swap' && !ids.includes(more)) say(`swap "${id}": no element has the id "${more}".`)
    }
  })
  return out
}
