<template>
  <UModal
    v-model:open="open"
    :dismissible="!installing"
    :close="!installing"
    :ui="{ content: 'sm:max-w-3xl' }"
    scrollable
  >
    <template #title>
      <span class="flex items-center gap-2">
        <UIcon name="i-lucide-store" class="size-5 text-primary" />
        <span>{{ selected ? 'Install ' + selected.name : 'Apps' }}</span>
      </span>
    </template>

    <template #description>
      <span v-if="selected">{{ selected.description || selected.id }}</span>
      <span v-else>Browse the store and install apps.</span>
    </template>

    <template #body>
      <template v-if="selected">
        <div class="space-y-4">
          <div class="flex items-center gap-3">
            <UButton
              icon="i-lucide-arrow-left"
              label="Back"
              size="xs"
              color="neutral"
              variant="ghost"
              :disabled="!!installing"
              @click="selected = null"
            />
            <AppIcon :id="selected.id" size="size-10" />
            <div class="min-w-0 flex-1">
              <p class="truncate text-sm font-medium">{{ selected.name }}</p>
              <div class="mt-0.5 flex flex-wrap items-center gap-1.5">
                <UBadge v-if="selected.version" color="neutral" variant="subtle" size="sm">
                  v{{ selected.version }}
                </UBadge>
                <UBadge v-if="selected.port" color="neutral" variant="subtle" size="sm">
                  port {{ selected.port }}
                </UBadge>
              </div>
            </div>
          </div>

          <div v-if="selected.appNotes" class="max-h-52 overflow-y-auto pr-1">
            <MarkdownNotes :value="selected.appNotes" />
          </div>

          <div v-if="mounts.length" class="space-y-3">
            <div>
              <p class="text-sm font-medium">Host folders</p>
              <p class="text-xs text-muted">
                Type the full path on this machine for each folder the app needs.
              </p>
            </div>
            <div v-for="slot in mounts" :key="slot.target" class="space-y-1">
              <div class="flex flex-wrap items-center gap-2">
                <p class="text-sm font-medium">{{ slot.label }}</p>
                <code class="text-xs text-muted">{{ slot.target }}</code>
                <UBadge v-if="slot.required" size="sm" color="warning" variant="subtle">
                  Required
                </UBadge>
                <UBadge v-if="slot.readOnly" size="sm" color="neutral" variant="subtle">
                  Read-only
                </UBadge>
              </div>
              <p v-if="slot.description" class="text-xs text-muted">{{ slot.description }}</p>
              <UInput v-model="slot.source" placeholder="/home/you/folder" class="w-full" />
            </div>
          </div>

          <EnvFields
            v-if="envFields.length || selected.customEnv"
            v-model="envValues"
            :fields="envFields"
            :allow-custom="selected.customEnv ?? false"
            :busy="!!installing"
          />
        </div>
      </template>

      <template v-else>
        <UAlert
          v-if="loaded && !domain"
          color="warning"
          variant="subtle"
          icon="i-lucide-triangle-alert"
          title="No domain configured"
          description="Set a domain in Settings before installing apps."
          class="mb-4"
        >
          <template #actions>
            <UButton
              size="sm"
              color="warning"
              variant="soft"
              label="Open Settings"
              @click="emit('open-settings')"
            />
          </template>
        </UAlert>

        <div
          v-if="loaded && !apps.length"
          class="flex flex-col items-center gap-3 py-12 text-center"
        >
          <UIcon name="i-lucide-store" class="size-10 text-muted" />
          <p class="text-muted">The store is empty.</p>
          <UButton
            color="neutral"
            variant="soft"
            icon="i-lucide-refresh-cw"
            label="Refresh store"
            :disabled="refreshing || busy"
            :loading="refreshing"
            @click="refreshStore"
          />
        </div>

        <template v-else>
          <div class="mb-4 max-w-sm">
            <UInput
              v-model="query"
              type="search"
              icon="i-lucide-search"
              placeholder="Search apps"
              class="w-full"
              aria-label="Search apps"
            />
          </div>

          <div
            v-if="loaded && !filtered.length"
            class="flex flex-col items-center gap-2 py-10 text-center"
          >
            <UIcon name="i-lucide-search-x" class="size-8 text-muted" />
            <p class="text-sm text-muted">No app matches “{{ query }}”.</p>
            <UButton color="neutral" variant="ghost" size="sm" label="Clear" @click="query = ''" />
          </div>

          <div v-else class="grid gap-3 sm:grid-cols-2">
            <UCard v-for="app in filtered" :key="app.id" :ui="{ body: 'p-3' }">
              <div class="flex items-center gap-3">
                <AppIcon :id="app.id" size="size-10" />
                <div class="min-w-0 flex-1">
                  <p class="truncate text-sm font-medium">{{ app.name }}</p>
                  <p class="line-clamp-2 text-xs text-muted">{{ app.description || app.id }}</p>
                </div>
                <UBadge v-if="app.installed" color="success" variant="subtle" size="sm">
                  Installed
                </UBadge>
                <UButton
                  v-else
                  size="xs"
                  icon="i-lucide-download"
                  label="Install"
                  :disabled="busy || !domain"
                  @click="selectApp(app)"
                />
              </div>
            </UCard>
          </div>
        </template>
      </template>
    </template>

    <template #footer>
      <div v-if="selected" class="flex w-full items-center justify-between gap-3">
        <p class="hidden text-xs text-muted sm:block">
          {{
            missingRequiredMounts
              ? 'Fill every required folder first.'
              : 'Install can take a few minutes.'
          }}
        </p>
        <div class="flex w-full justify-end gap-2 sm:w-auto">
          <UButton
            color="neutral"
            variant="ghost"
            label="Cancel"
            :disabled="!!installing"
            @click="selected = null"
          />
          <UButton
            icon="i-lucide-download"
            :label="installing ? 'Installing…' : 'Install'"
            :loading="!!installing"
            :disabled="!!installing || missingRequiredMounts"
            @click="installSelected"
          />
        </div>
      </div>
      <div v-else class="flex w-full justify-end">
        <UButton color="neutral" variant="ghost" label="Close" @click="open = false" />
      </div>
    </template>
  </UModal>
</template>

<script setup lang="ts">
import { computed, ref, shallowRef, watch } from 'vue'
import type { AppView, EnvField, Mount, MountSlot } from '~/composables/useApi'

const open = defineModel<boolean>('open', { default: false })
const emit = defineEmits<{ installed: [app: AppView]; 'open-settings': [] }>()

const api = useApi()
const toast = useToast()

const apps = shallowRef<AppView[]>([])
const query = shallowRef('')
const domain = shallowRef('')
const busy = shallowRef(false)
const refreshing = shallowRef(false)
const loaded = shallowRef(false)
const selected = shallowRef<AppView | null>(null)
const mounts = ref<MountSlot[]>([])
const envFields = shallowRef<EnvField[]>([])
const envValues = ref<Record<string, string>>({})
const installing = shallowRef('')

const filtered = computed(() => {
  const q = query.value.trim().toLowerCase()
  if (!q) return apps.value
  return apps.value.filter((app) =>
    [app.id, app.name, app.description].some((value) => (value ?? '').toLowerCase().includes(q)),
  )
})

const missingRequiredMounts = computed(() =>
  mounts.value.some((slot) => slot.required && !slot.source.trim()),
)

async function load() {
  busy.value = true
  try {
    const [list, cfg] = await Promise.all([api.apps(), api.domain()])
    apps.value = list ?? []
    domain.value = cfg.domain
  } catch (e: any) {
    toast.add({
      title: 'Could not load the store',
      description: e.message,
      color: 'error',
      icon: 'i-lucide-circle-alert',
    })
  } finally {
    busy.value = false
    loaded.value = true
  }
}

async function refreshStore() {
  refreshing.value = true
  try {
    await api.update()
    await load()
  } catch (e: any) {
    toast.add({
      title: 'Could not refresh the store',
      description: e.message,
      color: 'error',
      icon: 'i-lucide-circle-alert',
    })
  } finally {
    refreshing.value = false
  }
}

async function selectApp(app: AppView) {
  selected.value = app
  mounts.value = []
  envFields.value = []
  envValues.value = {}
  const [mountResult, envResult] = await Promise.allSettled([
    api.mounts(app.id),
    api.envFields(app.id),
  ])
  if (mountResult.status === 'fulfilled') {
    mounts.value = mountResult.value.mounts ?? []
  }
  if (envResult.status === 'fulfilled') {
    const fields = envResult.value.fields ?? []
    envFields.value = fields
    envValues.value = Object.fromEntries(fields.map((field) => [field.key, field.value]))
  }
}

async function installSelected() {
  const app = selected.value
  if (!app) return
  const mountList: Mount[] = mounts.value
    .filter((slot) => slot.source.trim())
    .map((slot) => ({ source: slot.source.trim(), target: slot.target, readOnly: slot.readOnly }))

  const env: Record<string, string> = { ...envValues.value }
  for (const field of envFields.value) {
    if (!(field.key in env)) env[field.key] = field.value
  }

  installing.value = app.id
  try {
    await api.install(app.id, mountList, Object.keys(env).length ? env : undefined)
    toast.add({
      title: app.name + ' installed and started',
      description: 'It is now listed on the home page.',
      color: 'success',
      icon: 'i-lucide-check',
    })
    selected.value = null
    open.value = false
    emit('installed', app)
  } catch (e: any) {
    toast.add({
      title: `Could not install ${app.name}`,
      description: e.message,
      color: 'error',
      icon: 'i-lucide-circle-alert',
    })
  } finally {
    installing.value = ''
  }
}

watch(open, (isOpen) => {
  if (!isOpen) return
  selected.value = null
  query.value = ''
  load()
})
</script>
