// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

// The commander as somebody uses it: the real page, program and database; only the game server is simulated
// (gameserver/). One path per flow that matters. The rules behind them (who may do what, limits, every identifier of a
// ban) have their Go and unit tests. run.sh starts everything and gives the addresses and the throwaway credentials.
import { readFileSync } from 'node:fs'
import { chromium, expect, test } from '@playwright/test'

const env = (name) =>
  process.env[name] ||
  (() => {
    throw new Error(`${name} is missing: start the test with run.sh`)
  })()
const PANEL = env('PANEL_ADDRESS'),
  COMMANDS = env('GAME_COMMANDS'),
  RCON_PORT = env('RCON_PORT')
const json = (path) => JSON.parse(readFileSync(new URL(path, import.meta.url), 'utf8'))
const players = json('players.json')
const pid = (name) => `pid${players.find((p) => p.name === name).id}`
const arabic = json('../../web/src/locales/ar.json')

test.describe.configure({ mode: 'serial' }) // one installation, used from the first start on

let browser, context, page
/** What went wrong in the page since the last look: uncaught errors, console errors, failed requests as "401 /path". */
let errors = []

function watch(p) {
  p.on('pageerror', (e) => errors.push(`uncaught: ${e.message}`))
  p.on('console', (m) => {
    if (m.type() !== 'error') return
    const status = /^Failed to load resource: the server responded with a status of (\d+)/.exec(m.text())?.[1]
    const error = status ? `${status} ${new URL(m.location().url).pathname}` : `console: ${m.text()}`
    if (error !== optional) errors.push(error)
  })
  return p
}
/** An answer that may come or not, at any time, while this is set. */
let optional
/** The answers that this step has to get, exactly these. Everything else in `errors` fails the test. */
async function refused(...want) {
  await expect.poll(() => errors).toEqual(want)
  errors = []
}

/** What the game server received, in order. */
const commands = () => readFileSync(COMMANDS, 'utf8').split('\n').filter(Boolean)
/** Every command so far that names a player. */
const aimed = () => commands().filter((c) => /\bpid\d/.test(c))

const row = (name) => page.getByTestId('data-row').filter({ has: page.getByRole('link', { name, exact: true }) })
const dialog = (p, title) => p.getByRole('dialog', { name: title })

/** Without a session the login page asks who is there, and whether the setup is still open (docs/api.md: 404 once it is done). */
const LOGIN_PAGE = ['401 /api/auth/me', '404 /api/setup']

async function logIn(password) {
  await page.getByLabel('Username').fill('admin')
  await page.getByLabel('Password', { exact: true }).fill(password)
  await page.getByRole('button', { name: 'Log in', exact: true }).click()
}

test.beforeAll(async () => {
  browser = process.env.BROWSER_CDP
    ? await chromium.connectOverCDP(process.env.BROWSER_CDP)
    : await chromium.launch({ executablePath: process.env.BROWSERTEST_BROWSER || undefined })
  context = await browser.newContext({ baseURL: PANEL, locale: 'en-US', viewport: { width: 1440, height: 900 } })
  page = watch(await context.newPage())
})
test.afterEach(async ({}, info) => {
  if (info.status !== info.expectedStatus) {
    for (const [i, p] of (context?.pages() ?? []).entries()) {
      await p.screenshot({ path: `out/failed-${i}.png`, mask: [p.locator('#su-code')] }).catch(() => {})
    }
  }
  const seen = errors
  errors = []
  expect(seen, 'errors in the page').toEqual([])
})
test.afterAll(async () => {
  await browser?.close()
})

test('first start: the setup code makes the administrator', async () => {
  await page.goto('/setup')
  await page.getByLabel('Setup code').fill(env('SETUP_CODE'))
  await page.getByLabel('Username').fill('admin')
  await page.getByLabel('New password', { exact: true }).fill(env('ADMIN_PASSWORD'))
  await page.getByLabel('Repeat').fill(env('ADMIN_PASSWORD'))
  await page.getByTestId('setup-submit').click()
  await expect(page.getByRole('heading', { name: 'No game server yet' })).toBeVisible()
  await expect(page.getByTestId('signed-in-d')).toHaveText('admin')
  await refused('401 /api/auth/me')
})

test('log out, a wrong password is refused, the right one logs in', async () => {
  // the server ends the event stream at the logout; whether the page still asks why depends on who is faster
  optional = '401 /api/auth/me'
  await page.getByRole('button', { name: 'Log out' }).click()
  await expect(page).toHaveURL(`${PANEL}/login`)
  await refused('404 /api/setup')
  await logIn(`${env('ADMIN_PASSWORD')}x`)
  await expect(page.getByRole('alert')).toHaveText('Wrong username or password.')
  await refused('401 /api/auth/login')
  optional = undefined
  await page.goto('/bans') // and nothing behind the login opens
  await expect(page).toHaveURL(/\/login\?next=/)
  await refused(...LOGIN_PAGE)
  await logIn(env('ADMIN_PASSWORD'))
  await expect(page).toHaveURL(`${PANEL}/bans`)
})

test('a server added through the form shows its players', async () => {
  await page.goto('/')
  await expect(page.getByRole('heading', { name: 'No game server yet' })).toBeVisible()
  await page.getByRole('main').getByRole('button', { name: 'Add server' }).click()
  await page.getByLabel('Name', { exact: true }).fill('Test server')
  await page.locator('#sf-host').fill('127.0.0.1')
  await page.getByLabel('RCON port').fill(RCON_PORT)
  await page.locator('#sf-password').fill(env('RCON_PASSWORD'))
  await dialog(page, 'Add server').getByRole('button', { name: 'Add server' }).click()
  await expect(page).toHaveURL(/\/servers\/[^/]+$/)
  await expect(page.getByTestId('data-row')).toHaveCount(players.length)
  for (const p of players) await expect(row(p.name)).toContainText(p.ip)
})

test('a kick removes exactly the chosen player', async () => {
  await row('Bert').getByTestId('row-kick').click()
  await dialog(page, 'Kick Bert').getByTestId('no-reason').click()
  await expect.poll(aimed).toEqual([`Kick ${pid('Bert')}`])
  await expect(row('Bert')).toHaveCount(0)
})

test('a ban removes exactly the chosen player and is in the list of bans', async () => {
  await row('Cora').getByTestId('row-more').click()
  await page.getByTestId('menu-ban').click()
  await dialog(page, 'Ban Cora').getByRole('button', { name: 'Cheating' }).click()
  await dialog(page, 'Ban Cora')
    .getByRole('button', { name: /^Ban (player|on)/ })
    .click()
  await expect.poll(aimed).toEqual([`Kick ${pid('Bert')}`, `ForceKick ${pid('Cora')} Banned: Cheating`])
  await expect(row('Cora')).toHaveCount(0)
  await page.goto('/bans')
  await expect(page.getByTestId('data-row')).toHaveCount(1)
  await expect(page.getByTestId('data-row')).toContainText('Cora')
  await expect(page.getByTestId('data-row')).toContainText('Cheating')
})

test('the retention is saved and still there after a reload', async () => {
  await page.getByTestId('nav-retention').click()
  const days = page.locator('#retention-days')
  await expect(days).toHaveValue('0') // kept for ever until somebody decides
  await days.fill('45')
  await page.getByTestId('retention-save').click()
  await expect(page.getByTestId('toasts')).toContainText('Retention saved')
  await page.reload()
  await expect(days).toHaveValue('45')
})

test('Arabic runs from right to left, and back', async () => {
  const pick = async (locale) => {
    await page.getByTestId('display-prefs-d').click()
    await page.locator('#lang-d').click()
    await page.locator(`#lang-d-list [data-value="${locale}"]`).click()
    await page.keyboard.press('Escape')
  }
  const sidebar = page.getByTestId('sidebar')
  await pick('ar')
  await expect(page.locator('html')).toHaveAttribute('dir', 'rtl')
  await expect(page.locator('html')).toHaveAttribute('lang', 'ar')
  await expect(page.getByTestId('nav-retention')).toHaveText(arabic.nav.retention)
  await expect.poll(async () => (await sidebar.boundingBox()).x).toBeGreaterThan(720)
  await pick('en')
  await expect(page.locator('html')).toHaveAttribute('dir', 'ltr')
  await expect(page.getByTestId('nav-retention')).toHaveText('Privacy: retention')
  await expect.poll(async () => (await sidebar.boundingBox()).x).toBe(0)
})

test('on a phone: the same kick, and nobody else was hit', async () => {
  const phone = await browser.newContext({
    baseURL: PANEL,
    locale: 'en-US',
    viewport: { width: 375, height: 667 },
    isMobile: true,
    hasTouch: true,
    storageState: await context.storageState(),
  })
  context = phone // the picture of a failure
  const p = watch(await phone.newPage())
  await p.goto('/')
  await p.getByRole('link', { name: /Test server/ }).tap()
  const player = (name) => p.getByTestId('player-row').filter({ hasText: name })
  await expect(p.getByTestId('player-row')).toHaveCount(3)
  await player('Dora').tap()
  await p.getByTestId('act-kick').tap()
  await dialog(p, 'Kick Dora').getByTestId('no-reason').tap()
  await expect(player('Dora')).toHaveCount(0)
  // two more looks at the player list: whatever follows a kick or the ban has happened
  const looks = () => commands().filter((c) => c.startsWith('ClientVarList')).length
  const before = looks()
  await expect.poll(looks).toBeGreaterThanOrEqual(before + 2)
  expect(aimed()).toEqual([`Kick ${pid('Bert')}`, `ForceKick ${pid('Cora')} Banned: Cheating`, `Kick ${pid('Dora')}`])
  await expect(p.getByTestId('player-row')).toHaveCount(2)
  await expect(player('Anna')).toBeVisible()
  await expect(player('Emil')).toBeVisible()
})
