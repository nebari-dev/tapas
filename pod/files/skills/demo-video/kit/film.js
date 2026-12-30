// The browser's side of a film. The author's film.html loads it and calls
// film({...}); make.mjs then hands it the times (plan.mjs) and asks for one
// moment after another. Every picture depends on its time alone: no timers,
// no animations, nothing kept from the picture before.
window.film = (spec) => (window.FILM = spec)

window.stage = (() => {
  const $ = (id) => document.getElementById(id)
  const clamp = (x) => Math.max(0, Math.min(1, x))
  const ease = (x) => (x < 0.5 ? 4 * x * x * x : 1 - (-2 * x + 2) ** 3 / 2)
  const over = (t, start, end) => clamp((t - start) / Math.max(0.001, end - start))
  const words = (el) => (el.innerText ?? '').split(/\s+/).filter((w) => /[\p{L}\p{N}]/u.test(w)).length
  let views, people, here, times, clicks, cursor, ring, box, title

  /** Builds what every film has around its views: the window, the opening title, the cursor. */
  async function open() {
    const { brand = {}, theme, accent } = window.FILM
    if (theme === 'dark') document.documentElement.dataset.theme = 'dark'
    if (accent) document.documentElement.style.setProperty('--accent', accent)
    views = [...document.querySelectorAll('.view')]
    const add = (parent, tag, cls, text) => {
      const el = document.createElement(tag)
      el.className = cls
      if (text) el.textContent = text
      parent.append(el)
      return el
    }
    const mark = (parent) => {
      const el = add(parent, 'div', 'brand')
      if (brand.logo) add(el, 'img', 'logo').src = brand.logo
      if (brand.name) add(el, 'span', '', brand.name)
    }
    // Everyone in the film stays in sight at the top, in the order they come,
    // and a frame goes to the one whose screen is shown.
    const strip = add(document.body, 'div', 'strip')
    mark(strip)
    const row = add(strip, 'div', 'people')
    here = add(row, 'div', 'here')
    people = new Map()
    for (const s of window.FILM.steps ?? []) {
      const v = $(s.view)
      if (!v?.dataset.who || people.has(v.dataset.who)) continue
      const el = add(row, 'div', 'person')
      add(el, 'span', 'face', v.dataset.who[0])
      const text = add(el, 'span', 'names')
      add(text, 'b', '', v.dataset.who)
      people.set(v.dataset.who, { el, where: add(text, 'span', 'where', v.dataset.place) })
    }
    for (const v of views) {
      v.frame = add(document.body, 'div', 'window')
      v.frame.append(v)
    }
    title = add(document.body, 'div', 'title')
    mark(title)
    add(title, 'h1', '', window.FILM.title?.name)
    add(title, 'p', '', window.FILM.title?.line)
    box = add(document.body, 'div', 'markbox')
    ring = add(document.body, 'div', 'ring')
    cursor = add(document.body, 'div', 'cursor')
    cursor.innerHTML = '<svg viewBox="0 0 24 24"><path d="M4 2l15 10-7 1.5L9 21z" fill="#111" stroke="#fff" stroke-width="1.4" stroke-linejoin="round"/></svg>'
    await document.fonts.ready
    await Promise.all([...document.images].map((i) => i.decode().catch(() => {})))
    // The words that are new in each element when it is first shown, without
    // those of elements that show later: a text is new once in a film,
    // whoever's screen it is on.
    const later = new Set((window.FILM.steps ?? []).flatMap((s) => (s.do ?? []).flatMap(([k, a, b]) => (k === 'show' ? [a] : k === 'swap' ? [b] : []))))
    const hold = {}
    const seen = new Set()
    const fresh = (text) => {
      const plain = text.trim().replace(/\s+/g, ' ')
      if (seen.has(plain)) return 0
      seen.add(plain)
      return plain.split(' ').filter((w) => /[\p{L}\p{N}]/u.test(w)).length
    }
    const read = (el, view) => {
      if (!el || hold[el.id]) return
      let n = 0
      const walk = document.createTreeWalker(el, NodeFilter.SHOW_TEXT)
      while (walk.nextNode()) {
        let p = walk.currentNode.parentElement
        if (p.closest('.quiet')) continue
        while (p !== el && !later.has(p.id)) p = p.parentElement
        if (p === el) n += fresh(walk.currentNode.data)
      }
      hold[el.id] = { [view.id]: n }
    }
    let view
    for (const s of window.FILM.steps ?? []) {
      const v = s.view ? views.find((x) => x.id === s.view) : view
      if (!v) continue
      if (v !== view) {
        view = v
        read(v, v)
        // Whose screen it is and where is read too, the first time.
        hold[v.id][v.id] += fresh(v.dataset.who ?? '') + fresh(v.dataset.place ?? '')
      }
      for (const [kind, id, to] of s.do ?? []) {
        if (kind === 'show') read($(id), v)
        if (kind === 'swap') read($(to), v)
        if (kind === 'type' || kind === 'text') seen.add(String(to))
      }
    }
    const opens = (v) => {
      const gone = [...v.querySelectorAll('[id]')].filter((el) => later.has(el.id) && !el.parentElement.closest([...later].map((id) => `#${id}`).join(',')))
      return words(v) - gone.reduce((n, el) => n + words(el), 0)
    }
    return {
      film: JSON.parse(JSON.stringify(window.FILM)),
      ids: [...document.querySelectorAll('[id]')].map((e) => e.id),
      views: views.map((v) => ({ id: v.id, who: v.dataset.who, place: v.dataset.place, words: opens(v) })),
      words: hold,
    }
  }

  /** Takes the times of plan.mjs and finds where the cursor goes. */
  function setTimes(p) {
    times = p
    for (const el of document.querySelectorAll('[id]')) el.written = el.textContent
    clicks = []
    for (const s of p.steps) for (const a of s.actions) if (a.kind === 'click') clicks.push(Object.assign(a, { view: s.view, x: 0, y: 0 }))
    for (const c of clicks) {
      at(c.press)
      const r = $(c.id).getBoundingClientRect()
      c.x = r.left + Math.min(r.width / 2, 260)
      c.y = r.top + r.height / 2
    }
  }

  /** Shows the moment t and returns what is on the screen as a text: the same text, the same picture. */
  function at(t) {
    const state = []
    const put = (el, what, value) => {
      if (el.style[what] !== value) el.style[what] = value
      state.push(value)
    }
    const step = times.steps.findLast((s) => t >= s.start) ?? times.steps[0]
    const shown = step.title ? times.steps[1].view : step.view
    // One person's screen is pushed away by the next one's.
    const before = times.steps[times.steps.indexOf(step) - 1]
    const last = step.moves > 0 && !before.title ? before.view : shown
    const slid = last === shown ? 1 : ease(over(t, step.start, step.start + step.moves))
    for (const v of views) {
      const x = v.id === shown ? 1600 * (1 - slid) : v.id === last && slid < 1 ? -1600 * slid : undefined
      put(v.frame, 'display', x === undefined ? 'none' : '')
      if (x !== undefined) put(v.frame, 'transform', `translateX(${x.toFixed(1)}px)`)
    }
    const [from, to] = [last, shown].map((id) => people.get($(id).dataset.who).el)
    put(here, 'left', `${(from.offsetLeft + (to.offsetLeft - from.offsetLeft) * slid).toFixed(1)}px`)
    put(here, 'width', `${to.offsetWidth}px`)
    for (const [who, p] of people) {
      const now = $(slid < 0.5 ? last : shown).dataset
      put(p.el, 'opacity', who === now.who ? '1' : '0.5')
      put(p.where, 'display', who === now.who ? '' : 'none')
      if (who === now.who && p.where.textContent !== now.place) p.where.textContent = now.place
      state.push(p.where.textContent)
    }
    // Every element as it is before anything is done to it, then each action up to t.
    const els = new Map()
    const el = (id) => els.get(id) ?? els.set(id, { opacity: 1, out: false, text: undefined, caret: false }).get(id)
    const acts = times.steps.flatMap((s) => s.actions)
    for (const a of acts.toReversed()) {
      if (a.kind === 'show') el(a.id).opacity = 0
      if (a.kind === 'hide') el(a.id).opacity = 1
      if (a.kind === 'swap') Object.assign(el(a.to), { out: true }) && Object.assign(el(a.id), { opacity: 1 })
      if (a.kind === 'type') el(a.id).text = null
    }
    let marked
    for (const a of acts) {
      if (t < a.start) break
      const k = over(t, a.start, a.end)
      if (a.kind === 'show') el(a.id).opacity = k
      if (a.kind === 'hide') el(a.id).opacity = 1 - k
      if (a.kind === 'swap') {
        el(a.id).out = true
        Object.assign(el(a.to), { out: false, opacity: k })
      }
      if (a.kind === 'text') Object.assign(el(a.id), { text: a.text, opacity: k })
      if (a.kind === 'type') Object.assign(el(a.id), { text: a.text.slice(0, Math.floor(k * a.text.length + 1e-6)), caret: k < 1 })
      if (a.kind === 'mark') marked = a
    }
    for (const [id, s] of els) {
      const e = $(id)
      put(e, 'display', s.out ? 'none' : '')
      put(e, 'opacity', s.opacity.toFixed(3))
      if (s.text !== undefined) {
        const text = s.text === null ? e.written : s.text
        if (e.textContent !== text) e.textContent = text
        e.classList.toggle('typing', s.caret)
        e.classList.toggle('typed', s.text !== null)
        state.push(text, s.caret)
      }
    }
    // The title is pushed away as a screen is, and uncovers the first one.
    const gone = step.title ? 0 : ease(over(t, times.steps[1].start, times.steps[1].start + times.steps[1].moves))
    put(title, 'transform', `translateX(${(-1600 * gone).toFixed(1)}px)`)
    put(title, 'display', gone < 1 ? '' : 'none')

    // The pointer is there on a screen where something is pressed. It rests
    // where it pressed last, and is on its way before the next press.
    const next = clicks.findIndex((c) => t < c.press)
    const goal = next < 0 ? clicks.at(-1) : clicks[next]
    const rest = next < 0 ? goal : (clicks[next - 1] ?? { x: 1100, y: 780 })
    put(cursor, 'opacity', !step.title && clicks.some((c) => c.view === shown) ? '1' : '0')
    if (goal) {
      const k = next < 0 ? 1 : ease(over(t, goal.start, goal.press))
      put(cursor, 'transform', `translate(${(rest.x + (goal.x - rest.x) * k).toFixed(1)}px,${(rest.y + (goal.y - rest.y) * k).toFixed(1)}px)`)
      const press = clicks.findLast((c) => t >= c.press)
      const p = press ? over(t, press.press, press.press + 0.4) : 1
      put(ring, 'opacity', p < 1 ? (1 - p).toFixed(3) : '0')
      if (press) put(ring, 'transform', `translate(${press.x.toFixed(1)}px,${press.y.toFixed(1)}px) scale(${(0.5 + p).toFixed(3)})`)
    }
    const markedStep = marked && times.steps.find((s) => s.actions.includes(marked))
    const m = marked && t < markedStep.end ? $(marked.id).getBoundingClientRect() : undefined
    put(box, 'opacity', m ? Math.min(over(t, marked.start, marked.end), 1 - over(t, markedStep.end - 0.25, markedStep.end)).toFixed(3) : '0')
    if (m) for (const [k, v] of Object.entries({ left: m.left - 8, top: m.top - 8, width: m.width + 16, height: m.height + 16 })) put(box, k, `${v.toFixed(1)}px`)
    return state.join('|')
  }

  /** What a person could not read at the moment on the screen, a line each. */
  function look() {
    const out = new Set()
    const name = (el) => `"${el.textContent.trim().replace(/\s+/g, ' ').slice(0, 40)}"`
    const view = views.find((v) => v.frame.style.display !== 'none')
    const frame = view.getBoundingClientRect()
    const walk = document.createTreeWalker(view, NodeFilter.SHOW_TEXT)
    while (walk.nextNode()) {
      const el = walk.currentNode.parentElement
      if (!walk.currentNode.data.trim() || !el.checkVisibility({ opacityProperty: true })) continue
      const range = document.createRange()
      range.selectNodeContents(walk.currentNode)
      const r = range.getBoundingClientRect()
      if (r.width === 0) continue
      if (r.right > frame.right + 1 || r.bottom > frame.bottom + 1 || r.left < frame.left - 1 || r.top < frame.top - 1) out.add(`${name(el)} is cut off at the edge of the picture`)
      for (let p = el; p && p !== view; p = p.parentElement) {
        const c = getComputedStyle(p)
        const b = p.getBoundingClientRect()
        if ((c.overflowX !== 'visible' && r.right > b.right + 1) || (c.overflowY !== 'visible' && r.bottom > b.bottom + 1)) out.add(`${name(el)} is cut off`)
      }
      if (parseFloat(getComputedStyle(el).fontSize) < 20) out.add(`${name(el)} is smaller than 20px`)
      const top = document.elementFromPoint(r.left + r.width / 2, r.top + Math.min(r.height / 2, 12))
      if (top && !el.contains(top) && !top.contains(el)) out.add(`${name(el)} has ${name(top)} on top of it`)
    }
    return [...out]
  }

  return { open, setTimes, at, look }
})()
