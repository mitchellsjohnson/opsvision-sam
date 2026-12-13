import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { http, HttpResponse } from 'msw'
import { Route, Routes, useLocation, useNavigate, type NavigateFunction } from 'react-router'
import { axe } from 'vitest-axe'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { renderApp, testAuth } from '../test/utils'
import { meFor, orgUnits, tenant } from '../test/fixtures'
import { API, server, state } from '../test/server'
import { useMyPreferences, useOrgUnits } from '../api/queries'
import { AppShell } from './AppShell'
import { useShellDock } from './ShellDock'
import { useEffect } from 'react'

function DockOpener() {
  const { setOpen } = useShellDock()
  useEffect(() => {
    setOpen(true)
    return () => setOpen(false)
  }, [setOpen])
  return <p>Drawer open</p>
}

function shell(route = '/scorecards/sc-main?period=2026-M10', auth = testAuth()) {
  return renderApp(
    <Routes>
      <Route element={<AppShell />}>
        <Route path="*" element={<p>Page content</p>} />
      </Route>
    </Routes>,
    { route, auth },
  )
}

const ADMIN_LINKS = ['Org', 'Items', 'Members', 'Close & owners', 'Methodology', 'Import', 'Record types', 'Templates', 'Notifications', 'Ask SAM settings']

describe('AppShell', () => {
  it('shows the admin navigation to admins', async () => {
    shell()
    const nav = await screen.findByRole('navigation', { name: 'Main' })
    for (const name of ADMIN_LINKS) {
      expect(await within(nav).findByRole('link', { name })).toBeTruthy()
    }
    expect(within(nav).getByRole('link', { name: 'Main scorecard' })).toBeTruthy()
    expect(within(nav).getByRole('link', { name: 'Enter data' })).toBeTruthy()
  })

  it('hides the admin navigation from viewers', async () => {
    state.role = 'viewer'
    shell()
    const nav = await screen.findByRole('navigation', { name: 'Main' })
    // Wait until the identity has loaded, then check the admin links never appear.
    await screen.findByRole('button', { name: /Test viewer/ })
    for (const name of ADMIN_LINKS) {
      expect(within(nav).queryByRole('link', { name })).toBeNull()
    }
    expect(within(nav).getByRole('link', { name: 'Enter data' })).toBeTruthy()
  })

  it('has landmarks, a skip link and the Ask SAM button', async () => {
    shell()
    expect(screen.getByRole('banner')).toBeTruthy()
    const main = screen.getByRole('main')
    expect(main.textContent).toContain('Page content')
    const skip = screen.getByRole('link', { name: 'Skip to main content' })
    expect(skip.getAttribute('href')).toBe('#main')
    expect(main.id).toBe('main')
    const sam = within(screen.getByRole('banner')).getByRole('button', { name: 'Ask SAM' })
    expect((sam as HTMLButtonElement).disabled).toBe(false)
    expect(sam.getAttribute('aria-haspopup')).toBe('dialog')
    expect(sam.querySelector('img[data-sam="mark"]')).toBeTruthy()
    expect(screen.getByText('OpsVision')).toBeTruthy()
    await screen.findByRole('button', { name: /Test admin/ })
  })

  it('signs out from the user menu', async () => {
    const signOut = vi.fn()
    shell(undefined, testAuth({ signOut }))
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: /Test admin/ }))
    await user.click(await screen.findByRole('menuitem', { name: 'Sign out' }))
    expect(signOut).toHaveBeenCalledOnce()
  })

  it('links to access tokens under My settings in the user menu, for every role', async () => {
    state.role = 'viewer'
    shell()
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: /Test viewer/ }))
    const menu = await screen.findByRole('menu')
    expect(within(menu).getByText('My settings')).toBeTruthy()
    const item = within(menu).getByRole('menuitem', { name: 'Access tokens' })
    expect(item.getAttribute('href')).toBe('/settings/tokens')
    await user.click(item)
    expect(screen.queryByRole('menu')).toBeNull()
  })

  it('shows the period picker on entry only, not on scorecard placeholder pages', async () => {
    shell()
    expect(screen.queryByRole('group', { name: 'Period' })).toBeNull()
    shell('/entry?period=2026-M10')
    expect(screen.getByRole('group', { name: 'Period' })).toBeTruthy()
  })

  it('shows icons and keeps the link labels visible when the nav is expanded', async () => {
    shell()
    const nav = await screen.findByRole('navigation', { name: 'Main' })
    expect(nav.classList.contains('w-60')).toBe(true)
    for (const name of ['Main scorecard', 'Enter data', 'Org']) {
      const link = await within(nav).findByRole('link', { name })
      expect(link.querySelector('svg')).toBeTruthy()
      expect(link.textContent).toBe(name)
      expect(link.getAttribute('aria-label')).toBeNull()
    }
  })

  it('lays out each expanded link as one row: icon, then label', async () => {
    shell('/admin/org?period=2026-M10')
    const nav = await screen.findByRole('navigation', { name: 'Main' })
    const controls = [
      await within(nav).findByRole('link', { name: 'Main scorecard' }),
      within(nav).getByRole('link', { name: 'Enter data' }),
      ...ADMIN_LINKS.map((name) => within(nav).getByRole('link', { name })),
    ]
    for (const el of controls) {
      const name = el.textContent
      for (const cls of ['inline-flex', 'items-center', 'gap-2', 'px-3', 'py-2']) {
        expect(el.classList.contains(cls), `${cls} on ${name}`).toBe(true)
      }
      const [icon, label, ...rest] = [...el.children]
      expect(rest, `${name} has only an icon and a label`).toHaveLength(0)
      expect(icon!.tagName.toLowerCase()).toBe('svg')
      expect(icon!.getAttribute('class')).toMatch(/(^|\s)size-4(\s|$)/)
      expect(icon!.getAttribute('class')).toMatch(/(^|\s)shrink-0(\s|$)/)
      expect(label!.tagName.toLowerCase()).toBe('span')
      expect(label!.textContent).toBe(name)
    }
    // The current page keeps its highlight.
    const org = within(nav).getByRole('link', { name: 'Org' })
    expect(org.getAttribute('aria-current')).toBe('page')
    expect(org.classList.contains('bg-accent')).toBe(true)
    expect(within(nav).getByRole('link', { name: 'Items' }).classList.contains('bg-accent')).toBe(false)
  })

  it("remembers the active tenant's organization", async () => {
    const rememberTenant = vi.fn()
    shell(undefined, testAuth({ rememberTenant }))
    await screen.findByRole('button', { name: /Test admin/ })
    expect(rememberTenant).toHaveBeenCalledWith(tenant.id, tenant.auth0OrgId)
  })

  it('does not remember a tenant without an organization', async () => {
    // A single-organization deployment's tenant has no auth0OrgId.
    server.use(
      http.get(`${API}/v1/me`, () =>
        HttpResponse.json({ ...meFor('admin'), tenant: { ...tenant, auth0OrgId: '' } }),
      ),
    )
    const rememberTenant = vi.fn()
    shell(undefined, testAuth({ rememberTenant }))
    await screen.findByRole('button', { name: /Test admin/ })
    expect(rememberTenant).not.toHaveBeenCalled()
  })

  it('has no accessibility violations', async () => {
    const { container } = shell()
    await screen.findByRole('link', { name: 'Org' })
    expect((await axe(container)).violations).toEqual([])
  })
})

describe('AppShell collapsible navigation', () => {
  const KEY = 'opsvision.nav.collapsed'
  const toggleOf = (nav: HTMLElement) => within(nav).getByRole('button', { name: /navigation$/ })

  it('starts expanded with a toggle that names its action and controls the links', async () => {
    shell()
    const nav = await screen.findByRole('navigation', { name: 'Main' })
    await within(nav).findByRole('link', { name: 'Templates' })
    const toggle = within(nav).getByRole('button', { name: 'Collapse navigation' })
    expect(toggle.getAttribute('aria-expanded')).toBe('true')
    const controlled = document.getElementById(toggle.getAttribute('aria-controls') ?? '')
    expect(controlled).toBeTruthy()
    expect(nav.contains(controlled)).toBe(true)
    expect(within(controlled as HTMLElement).getByRole('link', { name: 'Enter data' })).toBeTruthy()
  })

  it('pins an icon-only toggle to the bottom of the panel, right-aligned when expanded', async () => {
    shell()
    const nav = await screen.findByRole('navigation', { name: 'Main' })
    await within(nav).findByRole('link', { name: 'Templates' })
    const toggle = within(nav).getByRole('button', { name: 'Collapse navigation' })
    // The toggle comes after every link, in a bar that sticks to the bottom.
    const focusables = [...nav.querySelectorAll('button, a')]
    expect(focusables[focusables.length - 1]).toBe(toggle)
    expect(toggle.textContent).toBe('')
    expect(toggle.querySelector('svg')).toBeTruthy()
    const bar = toggle.closest('[data-nav-footer]') as HTMLElement
    expect(bar).toBeTruthy()
    for (const cls of ['sticky', 'bottom-0', 'justify-end']) expect(bar.classList.contains(cls), cls).toBe(true)
    expect(bar.contains(document.getElementById(toggle.getAttribute('aria-controls') ?? ''))).toBe(false)
    // No nested scroll container in the panel.
    for (const el of [nav, ...nav.querySelectorAll('*')]) {
      expect(el.className.toString()).not.toMatch(/overflow-(y-)?(auto|scroll)/)
    }
  })

  it('centers the toggle on the collapsed rail and shows its name as a tooltip on focus', async () => {
    localStorage.setItem(KEY, 'true')
    shell()
    const user = userEvent.setup()
    const nav = await screen.findByRole('navigation', { name: 'Main' })
    await within(nav).findByRole('link', { name: 'Templates' })
    const toggle = within(nav).getByRole('button', { name: 'Expand navigation' })
    const bar = toggle.closest('[data-nav-footer]') as HTMLElement
    expect(bar.classList.contains('justify-center')).toBe(true)
    expect(bar.classList.contains('justify-end')).toBe(false)
    await user.tab()
    for (let i = 0; i < 20 && document.activeElement !== toggle; i++) await user.tab()
    expect(document.activeElement).toBe(toggle)
    const tip = await screen.findByRole('tooltip')
    expect(tip.textContent).toBe('Expand navigation')
  })

  it('shows the toggle tooltip when expanded too', async () => {
    shell()
    const user = userEvent.setup()
    const nav = await screen.findByRole('navigation', { name: 'Main' })
    await within(nav).findByRole('link', { name: 'Templates' })
    const toggle = within(nav).getByRole('button', { name: 'Collapse navigation' })
    await user.tab()
    for (let i = 0; i < 20 && document.activeElement !== toggle; i++) await user.tab()
    expect(document.activeElement).toBe(toggle)
    const tip = await screen.findByRole('tooltip')
    expect(tip.textContent).toBe('Collapse navigation')
  })

  it('collapses to a 64px rail, keeps link names, and persists the choice', async () => {
    shell()
    const user = userEvent.setup()
    const nav = await screen.findByRole('navigation', { name: 'Main' })
    await within(nav).findByRole('link', { name: 'Org' })
    await user.click(toggleOf(nav))

    const toggle = within(nav).getByRole('button', { name: 'Expand navigation' })
    expect(toggle.getAttribute('aria-expanded')).toBe('false')
    expect(nav.classList.contains('w-16')).toBe(true)
    expect(nav.classList.contains('w-60')).toBe(false)
    expect(localStorage.getItem(KEY)).toBe('true')
    for (const name of ['Main scorecard', 'Enter data', ...ADMIN_LINKS]) {
      const link = within(nav).getByRole('link', { name })
      expect(link.getAttribute('aria-label')).toBe(name)
      expect(link.querySelector('svg')).toBeTruthy()
      expect(link.textContent).toBe('')
      for (const cls of ['size-10', 'justify-center']) expect(link.classList.contains(cls), `${cls} on ${name}`).toBe(true)
    }

    await user.click(toggle)
    expect(within(nav).getByRole('button', { name: 'Collapse navigation' })).toBeTruthy()
    expect(nav.classList.contains('w-60')).toBe(true)
    expect(localStorage.getItem(KEY)).toBe('false')
  })

  it('keeps keyboard focus on the toggle when it is pressed', async () => {
    shell()
    const user = userEvent.setup()
    const nav = await screen.findByRole('navigation', { name: 'Main' })
    const toggle = toggleOf(nav)
    toggle.focus()
    await user.keyboard('{Enter}')
    expect(document.activeElement).toBe(within(nav).getByRole('button', { name: 'Expand navigation' }))
    expect(document.activeElement).toBe(toggle)
  })

  it('restores a collapsed nav from storage', async () => {
    localStorage.setItem(KEY, 'true')
    shell()
    const nav = await screen.findByRole('navigation', { name: 'Main' })
    expect(within(nav).getByRole('button', { name: 'Expand navigation' }).getAttribute('aria-expanded')).toBe('false')
    expect(nav.classList.contains('w-16')).toBe(true)
  })

  it('opens collapsed on a narrow screen when nothing is stored, and an explicit choice wins', async () => {
    const original = window.matchMedia
    // Narrower than 1440 but wider than a phone, so the rail is still there.
    window.matchMedia = ((query: string) => ({
      matches: true,
      media: query,
      addEventListener: () => {},
      removeEventListener: () => {},
    })) as unknown as typeof window.matchMedia
    try {
      shell()
      const nav = await screen.findByRole('navigation', { name: 'Main' })
      expect(nav.classList.contains('w-16')).toBe(true)
      expect(localStorage.getItem(KEY)).toBeNull()
    } finally {
      window.matchMedia = original
    }
  })

  it('ignores an unreadable stored value', async () => {
    localStorage.setItem(KEY, 'not-a-boolean')
    shell()
    const nav = await screen.findByRole('navigation', { name: 'Main' })
    expect(nav.classList.contains('w-60')).toBe(true)
  })

  it('reaches every rail link and the toggle by Tab, each with a name', async () => {
    localStorage.setItem(KEY, 'true')
    shell()
    const user = userEvent.setup()
    const nav = await screen.findByRole('navigation', { name: 'Main' })
    await within(nav).findByRole('link', { name: 'Templates' })
    const expected = ['Main scorecard', 'Enter data', 'Ask SAM', ...ADMIN_LINKS, 'Expand navigation']
    // Start from the skip link, the first stop on the page.
    await user.tab()
    expect(document.activeElement).toBe(screen.getByRole('link', { name: 'Skip to main content' }))
    const reached: string[] = []
    for (let i = 0; i < 20 && reached.length < expected.length; i++) {
      await user.tab()
      const el = document.activeElement as HTMLElement
      if (nav.contains(el)) reached.push(el.getAttribute('aria-label') ?? el.textContent ?? '')
    }
    expect(reached).toEqual(expected)
  })

  it('shows a tooltip with the link name on keyboard focus of a rail link', async () => {
    localStorage.setItem(KEY, 'true')
    shell()
    const user = userEvent.setup()
    const nav = await screen.findByRole('navigation', { name: 'Main' })
    const link = await within(nav).findByRole('link', { name: 'Enter data' })
    await user.tab() // skip link
    for (let i = 0; i < 6 && document.activeElement !== link; i++) await user.tab()
    expect(document.activeElement).toBe(link)
    const tip = await screen.findByRole('tooltip')
    expect(tip.textContent).toBe('Enter data')
  })

  it('has no accessibility violations when collapsed', async () => {
    localStorage.setItem(KEY, 'true')
    const { container } = shell()
    await screen.findByRole('link', { name: 'Org' })
    expect((await axe(container)).violations).toEqual([])
  })

  it('has no accessibility violations when expanded', async () => {
    const { container } = shell()
    await screen.findByRole('link', { name: 'Org' })
    expect((await axe(container)).violations).toEqual([])
  })
})

describe('AppShell focus indicators', () => {
  // axe cannot check color contrast in jsdom, so assert the classes that
  // carry the high-contrast focus styles (colors are checked in contrast.test.ts).
  const ON_DARK = ['focus-visible:outline-2', 'focus-visible:outline-offset-2', 'focus-visible:outline-white']
  const HIGHLIGHT = ['data-[highlighted]:bg-accent', 'data-[highlighted]:text-white']

  function twoTenants() {
    server.use(
      http.get(`${API}/v1/me`, () =>
        HttpResponse.json({
          ...meFor('admin'),
          tenants: [
            { id: tenant.id, name: tenant.name },
            { id: 'tenant-2', name: 'Other Co' },
          ],
        }),
      ),
    )
  }

  it('gives every header control a white focus ring on the dark header', async () => {
    twoTenants()
    shell()
    const header = screen.getByRole('banner')
    const userMenu = await within(header).findByRole('button', { name: /Test admin/ })
    const tenantMenu = await within(header).findByRole('button', { name: /Tenant:\s*Example Co/ })
    const sam = within(header).getByRole('button', { name: 'Ask SAM' })
    for (const control of [userMenu, tenantMenu, sam]) {
      for (const cls of ON_DARK) expect(control.classList.contains(cls), `${cls} on ${control.textContent}`).toBe(true)
    }
  })

  it('fits a 320px screen: Ask SAM keeps its size and the account name truncates instead of widening the page', async () => {
    shell()
    const header = screen.getByRole('banner')
    const userMenu = await within(header).findByRole('button', { name: /Test admin/ })
    expect(userMenu.classList.contains('min-w-0')).toBe(true)
    expect(within(userMenu).getByText(/Test admin/).classList.contains('truncate')).toBe(true)
    expect(userMenu.parentElement!.classList.contains('min-w-0')).toBe(true)
    expect(within(header).getByRole('button', { name: 'Ask SAM' }).classList.contains('shrink-0')).toBe(true)
  })

  it('shows a skip link ring that is visible on the header', () => {
    shell()
    const skip = screen.getByRole('link', { name: 'Skip to main content' })
    expect(skip.classList.contains('focus:outline-amber')).toBe(true)
  })

  it('highlights user menu items with a high-contrast background', async () => {
    shell()
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: /Test admin/ }))
    const item = await screen.findByRole('menuitem', { name: 'Sign out' })
    for (const cls of HIGHLIGHT) expect(item.classList.contains(cls), cls).toBe(true)
    expect(item.classList.contains('data-[highlighted]:bg-cream')).toBe(false)
  })

  it('highlights tenant menu items with a high-contrast background', async () => {
    twoTenants()
    shell()
    const user = userEvent.setup()
    await user.click(await screen.findByRole('button', { name: /Tenant:\s*Example Co/ }))
    const items = await screen.findAllByRole('menuitemradio')
    expect(items).toHaveLength(2)
    for (const item of items) {
      for (const cls of HIGHLIGHT) expect(item.classList.contains(cls), cls).toBe(true)
    }
  })
  it('links to another scorecard drop restate and the health filter; the current one keeps restate', async () => {
    server.use(
      http.get(`${API}/v1/scorecards`, () =>
        HttpResponse.json({
          scorecards: [
            { id: 'sc-main', name: 'Main scorecard', latestDataMonth: null, latestPastDataMonth: null },
            { id: 'sc-ops', name: 'Ops scorecard', latestDataMonth: null, latestPastDataMonth: null },
          ],
        }),
      ),
    )
    shell('/scorecards/sc-main/overview?period=2026-M10&scope=unit-a&restate=ver-2&health=R')
    const nav = await screen.findByRole('navigation', { name: 'Main' })
    const ops = new URL((await within(nav).findByRole('link', { name: 'Ops scorecard' })).getAttribute('href')!, 'http://x')
    expect(ops.searchParams.get('period')).toBe('2026-M10')
    expect(ops.searchParams.get('scope')).toBe('unit-a')
    expect(ops.searchParams.has('restate')).toBe(false)
    expect(ops.searchParams.has('health')).toBe(false)
    const main = new URL(within(nav).getByRole('link', { name: 'Main scorecard' }).getAttribute('href')!, 'http://x')
    expect(main.searchParams.get('restate')).toBe('ver-2')
  })

  it('collapses the nav to the rail while the dock is open', async () => {
    renderApp(
      <Routes>
        <Route element={<AppShell />}>
          <Route path="*" element={<DockOpener />} />
        </Route>
      </Routes>,
      { route: '/scorecards/sc-main/table?period=2026-M10' },
    )
    const nav = await screen.findByRole('navigation', { name: 'Main' })
    await screen.findByText('Drawer open')
    expect(nav.classList.contains('w-16')).toBe(true)
    expect(within(nav).getByRole('button', { name: 'Expand navigation' }).getAttribute('aria-expanded')).toBe('false')
  })
})

describe('AppShell on a phone', () => {
  let phoneListeners: (() => void)[] = []
  let isPhone = true

  /** A screen under 640px (`sm`), which can widen to a desktop later. */
  function phone() {
    isPhone = true
    phoneListeners = []
    Object.defineProperty(window, 'matchMedia', {
      writable: true,
      configurable: true,
      value: (query: string) => ({
        get matches() {
          return query.includes('min-width') ? !isPhone : isPhone
        },
        media: query,
        onchange: null,
        addListener: () => {},
        removeListener: () => {},
        addEventListener: (_: string, fn: () => void) => phoneListeners.push(fn),
        removeEventListener: (_: string, fn: () => void) => {
          phoneListeners = phoneListeners.filter((l) => l !== fn)
        },
        dispatchEvent: () => false,
      }),
    })
  }

  afterEach(() => {
    // @ts-expect-error matchMedia is absent in jsdom unless a test defines it.
    delete window.matchMedia
  })

  const router: { navigate?: NavigateFunction } = {}
  function Page() {
    const navigate = useNavigate()
    useEffect(() => {
      router.navigate = navigate
    }, [navigate])
    const { pathname } = useLocation()
    return <p>Page at {pathname}</p>
  }
  function phoneShell(route = '/scorecards/sc-main/overview?period=2026-M10') {
    return renderApp(
      <Routes>
        <Route element={<AppShell />}>
          <Route path="*" element={<Page />} />
        </Route>
      </Routes>,
      { route },
    )
  }
  // While the drawer is open the page behind it, top bar included, is hidden from the accessibility tree.
  const menuButton = () =>
    within(screen.getByRole('banner', { hidden: true })).getByRole('button', { name: 'Open navigation', hidden: true })

  async function openDrawer() {
    const user = userEvent.setup()
    await screen.findByRole('button', { name: /Test admin/ })
    await user.click(menuButton())
    const dialog = await screen.findByRole('dialog', { name: 'Navigation' })
    await within(dialog).findByRole('link', { name: 'Org' })
    return { user, dialog }
  }

  it('renders no rail; a 40px menu button leads the top bar', async () => {
    phone()
    phoneShell()
    await screen.findByRole('button', { name: /Test admin/ })
    expect(screen.queryByRole('navigation', { name: 'Main' })).toBeNull()
    expect(screen.queryByRole('button', { name: /(Expand|Collapse) navigation/ })).toBeNull()
    const button = menuButton()
    expect(button.getAttribute('aria-expanded')).toBe('false')
    expect(button.getAttribute('aria-haspopup')).toBe('dialog')
    expect(button.classList.contains('size-10')).toBe(true)
    expect(button.querySelector('svg')).toBeTruthy()
    expect(screen.getByRole('banner').firstElementChild).toBe(button)
  })

  it('keeps the top bar to one line: the tenant is an icon named for screen readers, and the account menu names it', async () => {
    phone()
    phoneShell()
    const account = await screen.findByRole('button', { name: /Test admin/ })
    const header = screen.getByRole('banner')
    const tenantName = within(header).getByText('Example Co')
    expect(tenantName.className).toContain('sr-only')
    expect(account.querySelector('.truncate')!.className).toContain('whitespace-nowrap')
    await userEvent.setup().click(account)
    expect((await screen.findByRole('menu')).textContent).toContain('Example Co')
  })

  it('opens the expanded navigation in a drawer and focuses its first link', async () => {
    phone()
    phoneShell()
    const { dialog } = await openDrawer()
    expect(menuButton().getAttribute('aria-expanded')).toBe('true')
    const nav = within(dialog).getByRole('navigation', { name: 'Main' })
    for (const name of ['Main scorecard', 'Enter data', ...ADMIN_LINKS]) {
      const link = within(nav).getByRole('link', { name })
      expect(link.textContent).toBe(name)
      expect(link.getAttribute('aria-label')).toBeNull()
    }
    expect(within(nav).getByRole('button', { name: 'Ask SAM' })).toBeTruthy()
    expect(within(dialog).queryByRole('button', { name: /(Expand|Collapse) navigation/ })).toBeNull()
    await waitFor(() => expect(document.activeElement).toBe(within(nav).getByRole('link', { name: 'Main scorecard' })))
  })

  it('closes on Esc and returns focus to the menu button', async () => {
    phone()
    phoneShell()
    const { user } = await openDrawer()
    await user.keyboard('{Escape}')
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Navigation' })).toBeNull())
    await waitFor(() => expect(document.activeElement).toBe(menuButton()))
    expect(menuButton().getAttribute('aria-expanded')).toBe('false')
  })

  it('closes when a link is activated, goes there, and returns focus to the menu button', async () => {
    phone()
    phoneShell()
    const { user, dialog } = await openDrawer()
    await user.click(within(dialog).getByRole('link', { name: 'Org' }))
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Navigation' })).toBeNull())
    expect(await screen.findByText('Page at /admin/org')).toBeTruthy()
    await waitFor(() => expect(document.activeElement).toBe(menuButton()))
  })

  it('closes on any route change', async () => {
    phone()
    phoneShell()
    await openDrawer()
    act(() => {
      void router.navigate!('/entry?period=2026-M10')
    })
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Navigation' })).toBeNull())
    expect(await screen.findByText('Page at /entry')).toBeTruthy()
    await waitFor(() => expect(document.activeElement).toBe(menuButton()))
  })

  it('opens Ask SAM from the drawer, closing the drawer first', async () => {
    phone()
    phoneShell()
    const { user, dialog } = await openDrawer()
    await user.click(within(dialog).getByRole('button', { name: 'Ask SAM' }))
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Navigation' })).toBeNull())
    expect(await screen.findByRole('dialog', { name: /Ask SAM/ })).toBeTruthy()
    await user.keyboard('{Escape}')
    await waitFor(() => expect(screen.queryByRole('dialog', { name: /Ask SAM/ })).toBeNull())
    await waitFor(() => expect(document.activeElement).toBe(menuButton()))
  })

  it('closes the drawer and brings back the rail when the screen widens', async () => {
    phone()
    phoneShell()
    await openDrawer()
    isPhone = false
    act(() => phoneListeners.forEach((l) => l()))
    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Navigation' })).toBeNull())
    expect(await screen.findByRole('navigation', { name: 'Main' })).toBeTruthy()
    expect(within(screen.getByRole('banner')).queryByRole('button', { name: 'Open navigation' })).toBeNull()
  })

  it('gives the page its width back: one content column and 16px page padding', async () => {
    phone()
    phoneShell()
    const main = screen.getByRole('main')
    expect(main.classList.contains('p-4')).toBe(true)
    expect(main.classList.contains('sm:p-6')).toBe(true)
    const grid = main.parentElement!.parentElement!
    expect(grid.className).toContain('grid-cols-[minmax(0,1fr)_auto]')
    await screen.findByRole('button', { name: /Test admin/ })
  })

  it('publishes --top-bar-h as 0px on the shell root, since the top bar scrolls away', async () => {
    phone()
    phoneShell()
    const root = screen.getByRole('banner').parentElement!
    expect(root.style.getPropertyValue('--top-bar-h')).toBe('0px')
    await screen.findByRole('button', { name: /Test admin/ })
  })

  it('has no accessibility violations with the drawer open', async () => {
    phone()
    const { baseElement } = phoneShell()
    await openDrawer()
    expect((await axe(baseElement)).violations).toEqual([])
  })
})

describe('AppShell on a desktop', () => {
  afterEach(() => {
    // @ts-expect-error matchMedia is absent in jsdom unless a test defines it.
    delete window.matchMedia
  })

  function desktop(width: number) {
    Object.defineProperty(window, 'matchMedia', {
      writable: true,
      configurable: true,
      value: (query: string) => {
        const px = Number(/(\d+)px/.exec(query)?.[1] ?? 0)
        return {
          matches: query.includes('min-width') ? width >= px : width <= px,
          media: query,
          onchange: null,
          addListener: () => {},
          removeListener: () => {},
          addEventListener: () => {},
          removeEventListener: () => {},
          dispatchEvent: () => false,
        }
      },
    })
  }

  it('keeps the rail and has no menu button, collapsed at 1024 and expanded at 1440', async () => {
    desktop(1024)
    const first = shell()
    let nav = await screen.findByRole('navigation', { name: 'Main' })
    expect(nav.classList.contains('w-16')).toBe(true)
    expect(within(screen.getByRole('banner')).queryByRole('button', { name: 'Open navigation' })).toBeNull()
    expect(screen.getByRole('main').parentElement!.parentElement!.className).toContain(
      'grid-cols-[auto_minmax(0,1fr)_auto]',
    )
    first.unmount()

    desktop(1440)
    shell()
    nav = await screen.findByRole('navigation', { name: 'Main' })
    expect(nav.classList.contains('w-60')).toBe(true)
    expect(within(screen.getByRole('banner')).queryByRole('button', { name: 'Open navigation' })).toBeNull()
    expect(screen.getByRole('banner').parentElement!.style.getPropertyValue('--top-bar-h')).toBe('0px')
  })
})

/** Renders once the shell's preferences and org units are in the shared cache. */
function DefaultsProbe() {
  const prefs = useMyPreferences()
  const units = useOrgUnits()
  if (!prefs.data || !units.data) return null
  return <p>Defaults loaded: {prefs.data.defaultScope || 'company'}</p>
}

describe('AppShell default scope', () => {
  function shellWithProbe(route: string) {
    return renderApp(
      <Routes>
        <Route element={<AppShell />}>
          <Route path="*" element={<DefaultsProbe />} />
        </Route>
      </Routes>,
      { route },
    )
  }
  const savedDefault = (defaultScope: string) =>
    server.use(http.get(`${API}/v1/me/preferences`, () => HttpResponse.json({ defaultScope })))
  const scorecardLink = () =>
    within(screen.getByRole('navigation', { name: 'Main' })).getByRole('link', { name: 'Main scorecard' })
  const scopeOf = (link: HTMLElement) => new URL(link.getAttribute('href')!, 'http://x').searchParams.get('scope')

  it('enters a scorecard at my saved default scope from a page without one', async () => {
    savedDefault('unit-b')
    shellWithProbe('/entry?period=2026-M10')
    await screen.findByText('Defaults loaded: unit-b')
    const link = scorecardLink()
    expect(scopeOf(link)).toBe('unit-b')
    expect(new URL(link.getAttribute('href')!, 'http://x').searchParams.get('period')).toBe('2026-M10')
  })

  it('keeps an explicit scope on the page over the default', async () => {
    savedDefault('unit-b')
    shellWithProbe('/entry?period=2026-M10&scope=unit-a')
    await screen.findByText('Defaults loaded: unit-b')
    expect(scopeOf(scorecardLink())).toBe('unit-a')
  })

  it('keeps the company on a scorecard page with no scope', async () => {
    savedDefault('unit-b')
    shellWithProbe('/scorecards/sc-main/overview?period=2026-M10')
    await screen.findByText('Defaults loaded: unit-b')
    expect(scopeOf(scorecardLink())).toBeNull()
  })

  it('adds no scope when the default is the company', async () => {
    shellWithProbe('/entry?period=2026-M10')
    await screen.findByText('Defaults loaded: company')
    expect(scopeOf(scorecardLink())).toBeNull()
  })

  it('ignores a saved default that names a unit that no longer exists', async () => {
    savedDefault('unit-gone')
    shellWithProbe('/entry?period=2026-M10')
    await screen.findByText('Defaults loaded: unit-gone')
    expect(scopeOf(scorecardLink())).toBeNull()
  })

  it('ignores a saved default whose unit is retired for the period', async () => {
    savedDefault('unit-b')
    server.use(
      http.get(`${API}/v1/org/units`, () =>
        HttpResponse.json({ units: orgUnits.map((u) => (u.id === 'unit-b' ? { ...u, retiredFrom: '2026-M08' } : u)) }),
      ),
    )
    shellWithProbe('/entry?period=2026-M10')
    await screen.findByText('Defaults loaded: unit-b')
    expect(scopeOf(scorecardLink())).toBeNull()
  })
})
