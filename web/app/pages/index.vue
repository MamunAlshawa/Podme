<template>
  <div class="min-h-screen bg-canvas">
    <header class="border-b border-default">
      <div class="mx-auto flex max-w-6xl flex-wrap items-center gap-2 px-4 py-3">
        <div class="flex items-center gap-2">
          <img src="/logo.svg" alt="" class="size-7 rounded-md" width="28" height="28" />
          <span class="font-semibold">PodmeCli</span>
          <UBadge v-if="version" variant="subtle" color="neutral" size="sm">v{{ version }}</UBadge>
        </div>

        <div class="ml-auto flex items-center gap-1">
          <UButton icon="i-lucide-store" label="Apps" @click="appsOpen = true" />
          <UButton
            icon="i-lucide-settings"
            label="Settings"
            color="neutral"
            variant="ghost"
            @click="settingsOpen = true"
          />
          <UButton
            icon="i-lucide-log-out"
            size="sm"
            color="neutral"
            variant="ghost"
            aria-label="Sign out"
            @click="signOut"
          />
          <UButton
            :icon="colorMode.value === 'dark' ? 'i-lucide-sun' : 'i-lucide-moon'"
            size="sm"
            color="neutral"
            variant="ghost"
            :aria-label="
              colorMode.value === 'dark' ? 'Switch to light theme' : 'Switch to dark theme'
            "
            @click="toggleTheme"
          />
        </div>
      </div>
    </header>

    <main class="mx-auto max-w-6xl space-y-6 px-4 py-6">
      <AlphaWarning />

      <ResourcesWidget />

      <section class="space-y-3">
        <div class="flex items-center justify-between gap-3">
          <div>
            <h2 class="font-semibold">Installed apps</h2>
            <p class="text-xs text-muted">{{ loaded ? apps.length + ' installed' : 'Loading…' }}</p>
          </div>
          <UButton
            icon="i-lucide-refresh-cw"
            color="neutral"
            variant="ghost"
            :loading="busy"
            aria-label="Refresh installed apps"
            @click="load"
          />
        </div>

        <div
          v-if="loaded && !apps.length"
          class="flex flex-col items-center gap-3 py-14 text-center"
        >
          <UIcon name="i-lucide-package-open" class="size-10 text-muted" />
          <p class="text-muted">No apps installed.</p>
          <UButton icon="i-lucide-store" label="Browse apps" @click="appsOpen = true" />
        </div>

        <div v-else class="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
          <UCard v-for="app in apps" :key="app.id" :ui="{ body: 'p-4', footer: 'p-3' }">
            <div class="flex items-start gap-3">
              <AppIcon :id="app.id" size="size-12" />
              <div class="min-w-0 flex-1">
                <div class="flex items-start justify-between gap-2">
                  <p class="truncate font-medium">{{ app.name }}</p>
                  <UBadge :color="badgeColor(app)" variant="subtle" class="shrink-0 capitalize">
                    {{ app.error ? 'unknown' : app.activeState || 'unknown' }}
                  </UBadge>
                </div>
                <p class="line-clamp-2 text-xs text-muted">{{ app.description || app.id }}</p>
              </div>
            </div>

            <p v-if="app.error" class="mt-3 text-xs text-error">{{ app.error }}</p>
            <p v-else-if="app.noRoute" class="mt-3 text-xs text-muted">
              Service app; no web interface.
            </p>
            <a
              v-else-if="app.url"
              :href="app.url"
              target="_blank"
              rel="noreferrer"
              class="mt-3 inline-flex items-center gap-1 text-xs text-primary hover:underline"
            >
              <UIcon name="i-lucide-external-link" class="size-3.5" />
              {{ app.url }}
            </a>

            <template #footer>
              <div class="flex items-center gap-1">
                <UButton
                  size="xs"
                  color="neutral"
                  variant="ghost"
                  icon="i-lucide-key"
                  aria-label="Credentials"
                  title="Credentials"
                  @click="openCredentials(app)"
                />
                <UButton
                  v-if="app.hasEnvFields"
                  size="xs"
                  color="neutral"
                  variant="ghost"
                  icon="i-lucide-sliders-horizontal"
                  aria-label="Options"
                  title="Options"
                  @click="openEnv(app)"
                />
                <UButton
                  size="xs"
                  color="neutral"
                  variant="soft"
                  :icon="isActive(app) ? 'i-lucide-square' : 'i-lucide-play'"
                  :label="isActive(app) ? 'Stop' : 'Start'"
                  :disabled="busy"
                  @click="run(isActive(app) ? 'stop' : 'start', app)"
                />
                <UButton
                  size="xs"
                  color="error"
                  variant="ghost"
                  icon="i-lucide-trash-2"
                  aria-label="Remove"
                  title="Remove"
                  class="ml-auto"
                  :disabled="busy"
                  @click="askRemove(app)"
                />
              </div>
            </template>
          </UCard>
        </div>
      </section>
    </main>

    <AppsModal
      v-model:open="appsOpen"
      @installed="onInstalled"
      @open-settings="openSettingsFromApps"
    />
    <SettingsModal v-model:open="settingsOpen" />
    <CredentialsModal v-model:open="credOpen" :app="credApp" />
    <EnvModal v-model:open="envOpen" :app="envApp" @saved="load" />

    <UModal
      v-model:open="removeOpen"
      :dismissible="!removing"
      :close="!removing"
      :ui="{ content: 'sm:max-w-lg' }"
    >
      <template #title>
        <span class="flex items-center gap-2">
          <AppIcon v-if="pending" :id="pending.id" size="size-9" />
          <span>Remove {{ pending?.name }}</span>
        </span>
      </template>

      <template #description>
        Stops the app and deletes its systemd units and proxy route.
      </template>

      <template #body>
        <div class="rounded-lg border border-error/30 bg-error/5 p-3">
          <UCheckbox v-model="removeData" label="Also delete all app data" :disabled="removing" />
          <p class="mt-2 text-xs text-muted">
            Deletes every podme volume for {{ pending?.name }}. This cannot be undone.
          </p>
        </div>
      </template>

      <template #footer>
        <div class="flex w-full justify-end gap-2">
          <UButton
            color="neutral"
            variant="ghost"
            label="Cancel"
            :disabled="removing"
            @click="removeOpen = false"
          />
          <UButton
            color="error"
            icon="i-lucide-trash-2"
            :label="removing ? 'Removing…' : 'Remove'"
            :loading="removing"
            :disabled="removing"
            @click="confirmRemove"
          />
        </div>
      </template>
    </UModal>
  </div>
</template>

<script setup lang="ts">
import type { AppView } from '~/composables/useApi'

const api = useApi()
const toast = useToast()
const colorMode = useColorMode()
const auth = useAuth()

const version = ref('')
const apps = ref<AppView[]>([])
const busy = ref(false)
const loaded = ref(false)
const pending = ref<AppView | null>(null)
const removeOpen = ref(false)
const removeData = ref(false)
const removing = ref(false)
const appsOpen = ref(false)
const settingsOpen = ref(false)
const credApp = ref<AppView | null>(null)
const credOpen = ref(false)
const envApp = ref<AppView | null>(null)
const envOpen = ref(false)

function toggleTheme() {
  colorMode.preference = colorMode.value === 'dark' ? 'light' : 'dark'
}

async function signOut() {
  try {
    await api.logout()
  } catch {
    // Already signed out; still leave the page.
  }
  auth.status.value = null
  await navigateTo('/login')
}

async function load() {
  busy.value = true
  try {
    apps.value = await api.installed()
  } catch (e: any) {
    toast.add({
      title: 'Could not load apps',
      description: e.message,
      color: 'error',
      icon: 'i-lucide-circle-alert',
    })
  } finally {
    busy.value = false
    loaded.value = true
  }
}

async function run(action: 'start' | 'stop', app: AppView) {
  busy.value = true
  try {
    await api[action](app.id)
    toast.add({
      title: `${app.name} ${action === 'start' ? 'started' : 'stopped'}`,
      color: 'success',
      icon: 'i-lucide-check',
    })
    await load()
  } catch (e: any) {
    toast.add({
      title: `Could not ${action} ${app.name}`,
      description: e.message,
      color: 'error',
      icon: 'i-lucide-circle-alert',
    })
  } finally {
    busy.value = false
  }
}

function openCredentials(app: AppView) {
  credApp.value = app
  credOpen.value = true
}

function openEnv(app: AppView) {
  envApp.value = app
  envOpen.value = true
}

function askRemove(app: AppView) {
  pending.value = app
  removeData.value = false
  removeOpen.value = true
}

async function confirmRemove() {
  const app = pending.value
  if (!app) return
  removing.value = true
  try {
    await api.uninstall(app.id, removeData.value)
    toast.add({ title: `${app.name} removed`, color: 'success', icon: 'i-lucide-check' })
    removeOpen.value = false
    await load()
  } catch (e: any) {
    toast.add({
      title: `Could not remove ${app.name}`,
      description: e.message,
      color: 'error',
      icon: 'i-lucide-circle-alert',
    })
  } finally {
    removing.value = false
  }
}

function openSettingsFromApps() {
  appsOpen.value = false
  settingsOpen.value = true
}

async function onInstalled(app: AppView) {
  await load()
  try {
    const env = (await api.env(app.id)).env ?? {}
    if (Object.keys(env).length) {
      credApp.value = app
      credOpen.value = true
    }
  } catch {
    // Credentials can be opened later from the app card.
  }
}

function isActive(app: AppView) {
  return app.activeState === 'active'
}

function badgeColor(app: AppView) {
  if (app.error) return 'error'
  return app.activeState === 'active' ? 'success' : 'neutral'
}

onMounted(async () => {
  load()
  try {
    version.value = (await api.health()).version
  } catch {
    version.value = ''
  }
})
</script>
