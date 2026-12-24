export default defineNuxtConfig({
  // The UI is served as a static SPA from the Go binary. No SSR, no Nitro server.
  ssr: false,
  devtools: { enabled: false },
  modules: ['@nuxt/ui'],
  css: ['~/assets/css/main.css'],
  // The UI must work offline on loopback: bundle the icons the templates use and
  // never fall back to the Iconify API.
  icon: {
    clientBundle: { scan: true, sizeLimitKb: 512 },
    fallbackToApi: false,
  },
  // Follow the OS on the first visit; once the toggle picks a mode, the choice
  // is stored in localStorage and wins on the next visit.
  colorMode: { preference: 'system', fallback: 'dark' },
  app: {
    head: {
      title: 'PodmeCli',
      link: [{ rel: 'icon', type: 'image/svg+xml', href: '/logo.svg' }],
      meta: [
        { name: 'viewport', content: 'width=device-width, initial-scale=1' },
        { name: 'theme-color', content: '#eaf4ff', media: '(prefers-color-scheme: light)' },
        { name: 'theme-color', content: '#0f1c2e', media: '(prefers-color-scheme: dark)' },
      ],
    },
  },
  // `nuxt dev` proxies the API to the Go server so the browser stays same-origin.
  nitro: {
    devProxy: {
      '/api': { target: 'https://127.0.0.1:8090/api', changeOrigin: true, secure: false },
    },
  },
})
