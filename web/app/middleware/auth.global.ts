// Every page needs a session except /login.
export default defineNuxtRouteMiddleware(async (to) => {
  const status = await useAuth().refresh()

  // Server unreachable: let the page render and show its own error.
  if (!status) return

  if (!status.authenticated && to.path !== '/login') {
    return navigateTo('/login')
  }
  if (status.authenticated && to.path === '/login') {
    return navigateTo(status.timezoneSet ? '/' : '/welcome')
  }
  if (status.authenticated && !status.timezoneSet && to.path !== '/welcome') {
    return navigateTo('/welcome')
  }
  if (status.authenticated && status.timezoneSet && to.path === '/welcome') {
    return navigateTo('/')
  }
  if (status.authenticated && ['/store', '/resources', '/settings'].includes(to.path)) {
    return navigateTo('/')
  }
})
