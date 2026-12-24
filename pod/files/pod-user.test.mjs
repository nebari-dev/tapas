import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { existsSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { test } from 'node:test'

// pod-user.sh starts every app's command, including tmux, which shows each
// non-ASCII character as "_" unless the locale says UTF-8.
const script = join(import.meta.dirname, 'pod-user.sh')
const run = (env) =>
  execFileSync('bash', [script, 'sh', '-c', 'printf %s "$LANG"'], { env: { PATH: process.env.PATH, ...env }, encoding: 'utf8' })

test('sets a UTF-8 locale when the pod sets none', { skip: !existsSync('/usr/lib/locale/C.utf8') }, () => {
  assert.equal(run({}), 'C.UTF-8')
})

test('keeps a locale the pod already sets', () => {
  assert.equal(run({ LANG: 'en_GB.UTF-8' }), 'en_GB.UTF-8')
})

// On a machine that runs apps as processes the platform's files and the
// environment's activation are in folders the app is told of
// (JAVO_FILES_DIR and JAVO_ENV_DIR); a container has them at fixed paths.
test('reads the activation and the tools from the folders it is told of', () => {
  const dir = mkdtempSync(join(tmpdir(), 'pod-user-'))
  try {
    writeFileSync(join(dir, 'activate.sh'), 'export ACTIVATED=yes\n')
    const out = execFileSync('bash', [script, 'sh', '-c', 'printf "%s %s" "$ACTIVATED" "$PATH"'], {
      env: { PATH: process.env.PATH, JAVO_ENV_DIR: dir, JAVO_FILES_DIR: '/somewhere/files' },
      encoding: 'utf8',
    })
    assert.match(out, /^yes .*:\/somewhere\/files\/bin$/)
  } finally {
    rmSync(dir, { recursive: true })
  }
})

test('names the container paths when it is told of no folder', () => {
  const out = execFileSync('bash', [script, 'sh', '-c', 'printf %s "$PATH"'], { env: { PATH: '/usr/bin:/bin' }, encoding: 'utf8' })
  assert.equal(out, '/usr/bin:/bin:/opt/javo/bin')
})

// The install's theme reaches a framework that reads its look from the
// environment (Streamlit): pod-user.sh exports the settings of the theme
// JAVO_THEME names, from the brand kit in the platform's files.
const themed = (prepare, env, print) => {
  const dir = mkdtempSync(join(tmpdir(), 'pod-user-'))
  try {
    const files = join(dir, 'files')
    const home = join(dir, 'home')
    mkdirSync(join(files, 'brand', 'themes', 'sky'), { recursive: true })
    mkdirSync(home)
    writeFileSync(
      join(files, 'brand', 'themes', 'sky', 'env'),
      'STREAMLIT_THEME_FONT=Inter Tight, system-ui, sans-serif\nSTREAMLIT_THEME_LIGHT_PRIMARY_COLOR=#022791\n',
    )
    prepare?.({ dir, home })
    return execFileSync('bash', [script, 'sh', '-c', print], {
      cwd: dir,
      env: { PATH: process.env.PATH, HOME: home, JAVO_FILES_DIR: files, ...env },
      encoding: 'utf8',
    })
  } finally {
    rmSync(dir, { recursive: true })
  }
}
const printTheme = 'printf "%s|%s" "$STREAMLIT_THEME_FONT" "$STREAMLIT_THEME_LIGHT_PRIMARY_COLOR"'

test('gives the app the settings of the install\'s theme', () => {
  assert.equal(themed(null, { JAVO_THEME: 'sky' }, printTheme), 'Inter Tight, system-ui, sans-serif|#022791')
})

test('keeps a theme setting the app set itself', () => {
  const out = themed(null, { JAVO_THEME: 'sky', STREAMLIT_THEME_LIGHT_PRIMARY_COLOR: '#ff0000' }, printTheme)
  assert.equal(out, 'Inter Tight, system-ui, sans-serif|#ff0000')
})

test('sets nothing without a theme, or for a theme the kit does not have', () => {
  assert.equal(themed(null, {}, printTheme), '|')
  assert.equal(themed(null, { JAVO_THEME: 'gone' }, printTheme), '|')
})

test('leaves an app with a Streamlit theme of its own alone', () => {
  const own = ({ dir }) => {
    mkdirSync(join(dir, '.streamlit'))
    writeFileSync(join(dir, '.streamlit', 'config.toml'), '[server]\nport = 1\n\n[theme]\nprimaryColor = "#00ff00"\n')
  }
  assert.equal(themed(own, { JAVO_THEME: 'sky' }, printTheme), '|')
  const inHome = ({ home }) => {
    mkdirSync(join(home, '.streamlit'))
    writeFileSync(join(home, '.streamlit', 'config.toml'), '[theme.light]\nprimaryColor = "#00ff00"\n')
  }
  assert.equal(themed(inHome, { JAVO_THEME: 'sky' }, printTheme), '|')
  // A config that sets no theme does not count.
  const other = ({ dir }) => {
    mkdirSync(join(dir, '.streamlit'))
    writeFileSync(join(dir, '.streamlit', 'config.toml'), '[server]\nport = 1\n')
  }
  assert.equal(themed(other, { JAVO_THEME: 'sky' }, printTheme), 'Inter Tight, system-ui, sans-serif|#022791')
})

test('a theme setting is never run as a command', () => {
  const evil = ({ dir }) => writeFileSync(join(dir, 'files', 'brand', 'themes', 'sky', 'env'), 'STREAMLIT_THEME_FONT=$(touch ' + join(dir, 'ran') + ')\n')
  const out = themed(evil, { JAVO_THEME: 'sky' }, 'printf %s "$STREAMLIT_THEME_FONT"')
  assert.match(out, /^\$\(touch /)
})
