// Every page needs a session except /login.
export default defineNuxtRouteMiddleware(async (to) => {
  const status = await useAuth().refresh()

  // Server unreachable: let the page render and show its own error.
  if (!status) return

  // Static routes are served from directories and can arrive with a trailing
  // slash (for example /welcome/), so compare normalized paths.
  const path = to.path.length > 1 ? to.path.replace(/\/+$/, '') : to.path

  if (!status.authenticated && path !== '/login') {
    return navigateTo('/login')
  }
  if (status.authenticated && path === '/login') {
    return navigateTo(status.timezoneSet ? '/' : '/welcome')
  }
  if (status.authenticated && !status.timezoneSet && path !== '/welcome') {
    return navigateTo('/welcome')
  }
  if (status.authenticated && status.timezoneSet && path === '/welcome') {
    return navigateTo('/')
  }
  if (status.authenticated && ['/store', '/resources', '/settings'].includes(path)) {
    return navigateTo('/')
  }
})
