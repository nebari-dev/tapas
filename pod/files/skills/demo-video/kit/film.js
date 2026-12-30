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
  let views, times, clicks, cursor, ring, box, title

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
    const win = add(document.body, 'div', 'window')
    const bar = add(win, 'div', 'bar')
    mark(bar)
    for (const v of views) {
      win.append(v)
      v.placeLabel = add(bar, 'div', 'place', v.dataset.place)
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
    // The words of each element, without those of elements that show later.
    const later = new Set((window.FILM.steps ?? []).flatMap((s) => (s.do ?? []).flatMap(([k, a, b]) => (k === 'show' ? [a] : k === 'swap' ? [b] : []))))
    const hold = {}
    const own = (el) => {
      const cut = []
      for (const kid of el.querySelectorAll('.quiet, [id]')) {
        if ((kid.matches('.quiet') || later.has(kid.id)) && !cut.some((c) => c.contains(kid))) cut.push(kid)
      }
      return Math.max(0, words(el) - cut.reduce((n, c) => n + words(c), 0))
    }
    for (const v of views) for (const el of [v, ...v.querySelectorAll('[id]')]) if (el.id) hold[el.id] = { [v.id]: el.closest('.quiet') ? 0 : own(el) }
    return { film: JSON.parse(JSON.stringify(window.FILM)), ids: [...document.querySelectorAll('[id]')].map((e) => e.id), views: views.map((v) => v.id), words: hold }
  }

  /** Takes the times of plan.mjs and finds where the cursor goes. */
  function setTimes(p) {
    times = p
    for (const el of document.querySelectorAll('[id]')) el.written = el.textContent
    clicks = []
    for (const s of p.steps) for (const a of s.actions) if (a.kind === 'click') clicks.push(Object.assign(a, { view: s.view, x: 0, y: 0 }))
    for (const c of clicks) {
      at(c.start)
      const r = $(c.id).getBoundingClientRect()
      c.x = r.left + Math.min(r.width / 2, 260)
      c.y = r.top + r.height / 2
    }
  }

  const DOWN = 0.7 // of a click's time the cursor is there and presses

  /** Shows the moment t and returns what is on the screen as a text: the same text, the same picture. */
  function at(t) {
    const state = []
    const put = (el, what, value) => {
      if (el.style[what] !== value) el.style[what] = value
      state.push(value)
    }
    const step = times.steps.findLast((s) => t >= s.start) ?? times.steps[0]
    const shown = step.title ? times.steps[1].view : step.view
    const opened = times.steps.findLast((s, i) => t >= s.start && !s.title && s.view === shown && times.steps[i - 1].view !== shown)
    for (const v of views) {
      const on = v.id === shown
      put(v, 'display', on ? '' : 'none')
      put(v.placeLabel, 'display', on ? '' : 'none')
      if (on) put(v, 'opacity', over(t, (opened?.start ?? 0) + 0.05, (opened?.start ?? 0) + 0.35).toFixed(3))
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
    put(title, 'opacity', step.title ? '1' : (1 - over(t, times.steps[0].end, times.steps[0].end + 0.35)).toFixed(3))

    // The cursor is there in a view where something is clicked. It rests
    // where it clicked last, and leaves in time for the next click.
    const next = clicks.findIndex((c) => t < c.end)
    const here = next < 0 ? clicks.at(-1) : clicks[next]
    const from = next < 0 ? here : (clicks[next - 1] ?? { x: 1100, y: 760 })
    put(cursor, 'opacity', !step.title && clicks.some((c) => c.view === shown) ? '1' : '0')
    if (here) {
      const arrive = here.start + (here.end - here.start) * DOWN
      const k = next < 0 ? 1 : ease(over(t, here.start, arrive))
      put(cursor, 'transform', `translate(${(from.x + (here.x - from.x) * k).toFixed(1)}px,${(from.y + (here.y - from.y) * k).toFixed(1)}px)`)
      const press = next < 0 ? 1 : over(t, arrive, here.end)
      put(ring, 'opacity', press > 0 && press < 1 ? (1 - press).toFixed(3) : '0')
      put(ring, 'transform', `translate(${here.x.toFixed(1)}px,${here.y.toFixed(1)}px) scale(${(0.5 + press).toFixed(3)})`)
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
    const view = views.find((v) => v.style.display !== 'none')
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
