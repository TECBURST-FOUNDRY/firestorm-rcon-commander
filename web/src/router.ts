// SPDX-License-Identifier: AGPL-3.0-only
// Copyright (C) 2026 TECBURST and contributors

import { createRouter, createWebHistory } from 'vue-router'
import { useAuth, PERM } from './stores/auth'
import { t } from './i18n'
import { backClosesDialog } from './lib/openDialogs'
import { samePage } from './lib/urlState'
import { isChunkError, recoverInBrowser } from './lib/staleBuild'

export const router = createRouter({
  history: createWebHistory(),
  scrollBehavior: (to, from, saved) => saved ?? (to.path === from.path ? undefined : { top: 0 }),
  routes: [
    { path: '/login', component: () => import('./views/LoginView.vue'), meta: { title: 'login.title', public: true } },
    { path: '/setup', component: () => import('./views/SetupView.vue'), meta: { title: 'setup.title', public: true } },
    { path: '/no-access', component: () => import('./views/NoAccessView.vue'), meta: { title: 'noAccess.title' } },
    {
      path: '/invite',
      component: () => import('./views/InviteView.vue'),
      meta: { title: 'invite.acceptTitle', public: true },
    },
    {
      path: '/',
      component: () => import('./components/AppShell.vue'),
      children: [
        { path: '', component: () => import('./views/FleetView.vue'), meta: { title: 'nav.fleet' } },
        {
          path: 'servers/:id/:tab?',
          component: () => import('./views/ServerView.vue'),
          meta: { title: 'nav.fleet', back: '/' },
        },
        { path: 'bans', component: () => import('./views/BansView.vue'), meta: { title: 'nav.bans' } },
        { path: 'updates', component: () => import('./views/UpdatesView.vue'), meta: { title: 'nav.updates' } },
        {
          path: 'users',
          component: () => import('./views/admin/UsersView.vue'),
          meta: { title: 'nav.users', back: '/menu/admin', global: PERM.usersManage },
        },
        {
          path: 'users/:id',
          component: () => import('./views/admin/UserView.vue'),
          meta: { title: 'nav.users', back: '/users', global: PERM.usersManage },
        },
        {
          path: 'roles',
          component: () => import('./views/admin/RolesView.vue'),
          meta: { title: 'nav.roles', back: '/menu/admin', global: PERM.rbacManage },
        },
        {
          path: 'roles/:id',
          component: () => import('./views/admin/RoleEditView.vue'),
          meta: { title: 'nav.roles', back: '/roles', global: PERM.rbacManage },
        },
        {
          path: 'providers',
          component: () => import('./views/admin/ProvidersView.vue'),
          meta: { title: 'nav.providers', back: '/menu/admin', global: PERM.authManage },
        },
        {
          path: 'groups',
          component: () => import('./views/admin/GroupsView.vue'),
          meta: { title: 'nav.groups', back: '/menu/admin', global: PERM.rbacManage },
        },
        {
          path: 'access',
          component: () => import('./views/admin/AccessView.vue'),
          meta: { title: 'nav.access', back: '/menu/admin', global: PERM.rbacManage },
        },
        {
          path: 'audit',
          component: () => import('./views/admin/AuditView.vue'),
          meta: { title: 'nav.audit', back: '/menu/admin', any: PERM.audit },
        },
        {
          path: 'retention',
          component: () => import('./views/admin/RetentionView.vue'),
          meta: { title: 'nav.retention', back: '/menu/admin', global: PERM.authManage },
        },
        {
          path: 'config',
          component: () => import('./views/admin/ConfigView.vue'),
          meta: { title: 'nav.config', back: '/menu/admin', global: PERM.authManage },
        },
        {
          path: 'account/security',
          component: () => import('./views/SecurityView.vue'),
          meta: { title: 'security.title', back: '/menu' },
        },
        {
          path: 'tokens',
          component: () => import('./views/TokensView.vue'),
          meta: { title: 'tokens.title', back: '/menu' },
        },
        {
          path: 'password',
          component: () => import('./views/PasswordView.vue'),
          meta: { title: 'password.title', back: '/menu' },
        },
        {
          path: 'menu/:section(admin|display)?',
          component: () => import('./views/MenuView.vue'),
          meta: { title: 'nav.menu' },
        },
        { path: ':rest(.*)*', component: () => import('./views/NotFoundView.vue'), meta: { title: 'notFound.title' } },
      ],
    },
  ],
})

backClosesDialog(router)
router.beforeEach(async (to) => {
  const auth = useAuth()
  // only an answer of the panel (a session or a 401) counts: when it cannot be reached the page says so and tries again
  // (BootError.vue); the navigation waits and is not decided on a guess
  if (!auth.checked) {
    try {
      await auth.load()
    } catch {
      return false
    }
  }
  if (!to.meta.public && !auth.me) return { path: '/login', query: to.fullPath !== '/' ? { next: to.fullPath } : {} }
  // a login that must still enrol a second factor has one page, and the phone's menu for language and sign-out (the server refuses everything else)
  if (auth.me?.stage === 'enrol')
    return to.path === '/account/security' || to.path === '/menu' || to.path === '/menu/display'
      ? undefined
      : '/account/security'
  // a provider account that nobody has granted anything yet has one page
  if (auth.me?.waiting) return to.path === '/no-access' ? undefined : '/no-access'
  if (to.path === '/no-access') return auth.me ? '/' : '/login'
  if ((to.path === '/login' || to.path === '/setup') && auth.me) return '/'
  // what the account may not use is not there (the server refuses it anyway)
  if (to.meta.global && !auth.canGlobal(to.meta.global as string)) return '/'
  if (to.meta.any && !auth.canAny(to.meta.any as string) && !auth.canEverywhere(to.meta.any as string)) return '/'
})
router.afterEach((to, from) => {
  // only the query changed (a filter, an open row): the title of the page stands, a server's page has set its own
  if (samePage(to, from)) return
  const key = to.meta.title as string | undefined
  document.title = key ? `${t(key)} · ${t('app.short')}` : t('app.short')
})
// A file of this build is gone (the panel was updated while this tab stayed open): this navigation loads the new
// index.html onto the address asked for, once. Nothing but a navigation does that, so no open form is thrown away.
router.onError((err, to) => {
  if (isChunkError(err)) void recoverInBrowser(to.fullPath)
  else console.error(err)
})
