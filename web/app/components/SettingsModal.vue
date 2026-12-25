<template>
  <UModal
    v-model:open="open"
    title="Settings"
    description="Proxy, timezone, store, updates, backups and cleanup."
    :ui="{ content: 'sm:max-w-3xl' }"
    scrollable
  >
    <template #body>
      <div class="space-y-6">
        <section class="space-y-3">
          <div class="flex items-center justify-between gap-3">
            <h3 class="text-sm font-semibold">Proxy</h3>
            <UBadge :color="caddyActive ? 'success' : 'error'" variant="subtle">
              {{ caddyActive ? 'running · ' + bind + ':' + port : 'not running' }}
            </UBadge>
          </div>
          <p class="text-xs text-muted">
            Apps are published at {{ scheme }}://&lt;app&gt;.{{ domain || 'example.com' }}.
          </p>

          <UFormField label="Domain">
            <UInput v-model="domain" placeholder="example.com" class="w-full" :disabled="busy" />
          </UFormField>
          <UFormField label="TLS">
            <USelect v-model="tls" :items="tlsOptions" class="w-full" :disabled="busy" />
          </UFormField>
          <p class="text-xs text-muted">{{ tlsHelp }}</p>

          <template v-if="tls === 'acme'">
            <UFormField label="ACME email">
              <UInput
                v-model="email"
                placeholder="you@example.com"
                class="w-full"
                :disabled="busy"
              />
            </UFormField>
            <UCheckbox
              v-model="acmeStaging"
              label="Let's Encrypt staging (untrusted certificates, for testing)"
            />
            <p class="text-xs text-muted">
              The domain must resolve to this host and ports 80 and 443 must reach the proxy.
            </p>
          </template>

          <template v-if="tls === 'internal'">
            <UButton
              icon="i-lucide-download"
              label="Download local CA"
              to="/api/tls/ca"
              external
              variant="subtle"
            />
            <p class="text-xs text-muted">
              Caddy signs with its own CA. Trust this file on each client or browsers warn.
            </p>
          </template>

          <UFormField label="Bind address">
            <USelect v-model="bind" :items="bindOptions" class="w-full" :disabled="busy" />
          </UFormField>
          <p class="text-xs text-muted">
            127.0.0.1 keeps the proxy private behind your own front proxy. 0.0.0.0 lets requests
            from the network reach caddy directly.
          </p>

          <UButton
            label="Save & apply"
            :disabled="busy || !domain"
            :loading="action === 'proxy'"
            @click="applyProxy"
          />
        </section>

        <USeparator />

        <section class="space-y-3">
          <h3 class="text-sm font-semibold">Timezone</h3>
          <p class="text-xs text-muted">
            Used as <code>TZ</code> for every app installed from now on. Existing apps keep theirs
            until you reinstall them.
          </p>
          <UFormField label="Timezone">
            <TimezonePicker
              v-model="timezone"
              :items="timezones"
              :placeholder="tzSuggested || 'Etc/UTC'"
              :disabled="busy"
            />
          </UFormField>
          <p v-if="!tzConfigured" class="text-xs text-muted">
            Not set yet. The host suggests {{ tzSuggested }}.
          </p>
          <UButton
            label="Save timezone"
            :loading="action === 'timezone'"
            :disabled="busy || !timezone"
            @click="saveTimezone"
          />
        </section>

        <USeparator />

        <section class="space-y-3">
          <h3 class="text-sm font-semibold">Store</h3>
          <p class="text-xs text-muted">
            Refresh the app store and check installed apps for updates.
          </p>
          <UButton
            icon="i-lucide-refresh-cw"
            label="Refresh & check"
            :disabled="busy"
            :loading="action === 'store'"
            @click="refreshStore"
          />
          <ul v-if="updates.length" class="space-y-1 text-sm">
            <li v-for="u in updates" :key="u.name" class="flex items-center justify-between gap-3">
              <span>{{ u.name }}</span>
              <UBadge color="info" variant="subtle">{{ u.version }}</UBadge>
            </li>
          </ul>
        </section>

        <USeparator />

        <section class="space-y-3">
          <div class="flex items-center justify-between gap-3">
            <h3 class="text-sm font-semibold">Podme</h3>
            <UBadge variant="subtle" color="neutral">v{{ version || 'unknown' }}</UBadge>
          </div>
          <p class="text-xs text-muted">
            Updates come from the latest release on
            <a
              href="https://github.com/MamunAlshawa/Podme/releases"
              target="_blank"
              rel="noreferrer"
              class="text-primary"
              >GitHub</a
            >.
          </p>
          <div class="flex flex-wrap items-center gap-2">
            <UButton
              icon="i-lucide-refresh-cw"
              label="Check for updates"
              :disabled="busy"
              :loading="action === 'check'"
              @click="checkVersion"
            />
            <UButton
              v-if="latest"
              icon="i-lucide-arrow-up-circle"
              :label="'Update to ' + latest"
              :disabled="busy"
              :loading="action === 'upgrade'"
              @click="upgrade"
            />
          </div>
        </section>

        <USeparator />

        <section class="space-y-3">
          <h3 class="text-sm font-semibold">Backup</h3>
          <p class="text-xs text-muted">
            Export stops every app for a consistent snapshot and leaves them stopped. The archive
            holds the volumes and saved app settings, including secrets. Import validates the
            archive before replacing idle volumes; in-use volumes are merged non-atomically. After
            an import, run setup and reinstall the listed apps.
          </p>
          <UButton
            icon="i-lucide-download"
            label="Export"
            :disabled="busy"
            :loading="action === 'export'"
            @click="exportBackup"
          />
          <div class="flex items-end gap-2">
            <UFormField label="Archive path" class="flex-1">
              <UInput
                v-model="importPath"
                placeholder="/path/to/podme.tar.zst"
                class="w-full"
                :disabled="busy"
              />
            </UFormField>
            <UButton
              icon="i-lucide-upload"
              label="Import"
              :disabled="busy || !importPath"
              :loading="action === 'import'"
              @click="importBackup"
            />
          </div>
        </section>

        <USeparator />

        <section class="space-y-3">
          <h3 class="text-sm font-semibold text-error">Danger zone</h3>
          <p class="text-xs text-muted">
            Deletes every podme volume, including caddy state. This cannot be undone.
          </p>
          <div v-if="!purgeArmed">
            <UButton
              color="error"
              variant="soft"
              icon="i-lucide-trash-2"
              label="Purge volumes"
              :disabled="busy"
              @click="armPurge"
            />
          </div>
          <div v-else class="flex flex-wrap items-end gap-2">
            <UFormField label="Type purge to confirm" class="min-w-48 flex-1">
              <UInput v-model="purgeInput" placeholder="purge" class="w-full" :disabled="busy" />
            </UFormField>
            <UButton
              color="neutral"
              variant="ghost"
              label="Cancel"
              :disabled="busy"
              @click="disarmPurge"
            />
            <UButton
              color="error"
              icon="i-lucide-trash-2"
              :label="action === 'purge' ? 'Purging…' : 'Purge'"
              :loading="action === 'purge'"
              :disabled="busy || purgeInput !== 'purge'"
              @click="purge"
            />
          </div>
        </section>
      </div>
    </template>

    <template #footer>
      <div class="flex w-full justify-end">
        <UButton color="neutral" variant="ghost" label="Close" @click="open = false" />
      </div>
    </template>
  </UModal>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import type { Update } from '~/composables/useApi'

const open = defineModel<boolean>('open', { default: false })

const api = useApi()
const toast = useToast()
const { busy, action, run } = useAction()

const domain = ref('')
const scheme = ref('http')
const tls = ref('internal')
const email = ref('')
const acmeStaging = ref(false)
const bind = ref('127.0.0.1')
const port = ref(0)
const caddyActive = ref(false)

const timezone = ref('')
const tzSuggested = ref('')
const tzConfigured = ref(true)
const timezones = ref<string[]>([])

const updates = ref<Update[]>([])
const version = ref('')
const latest = ref('')
const importPath = ref('')
const purgeArmed = ref(false)
const purgeInput = ref('')

const tlsOptions = [
  { label: 'internal · local CA (home server)', value: 'internal' },
  { label: 'acme · Let\u2019s Encrypt (public server)', value: 'acme' },
]

const tlsHelp = computed(
  () =>
    ({
      internal: 'Caddy signs with its own CA, so https works offline once clients trust it.',
      acme: 'Caddy requests a certificate from Let\u2019s Encrypt for the UI and every app host.',
    })[tls.value] ?? '',
)

const bindOptions = computed(() => {
  const options = [
    { label: 'Loopback only · 127.0.0.1', value: '127.0.0.1' },
    { label: 'All interfaces · 0.0.0.0', value: '0.0.0.0' },
  ]
  if (options.some((o) => o.value === bind.value)) return options
  return [{ label: bind.value, value: bind.value }, ...options]
})

async function refreshProxy() {
  const [cfg, net, tlsCfg] = await Promise.all([api.domain(), api.bind(), api.tls()])
  domain.value = cfg.domain
  scheme.value = tlsCfg.scheme
  tls.value = tlsCfg.tls
  email.value = tlsCfg.email
  acmeStaging.value = tlsCfg.acmeStaging
  bind.value = net.bind
  port.value = net.port
  caddyActive.value = net.caddyActive
}

async function loadTimezone() {
  const tz = await api.timezone()
  timezone.value = tz.timezone
  tzSuggested.value = tz.suggested
  tzConfigured.value = tz.configured
  timezones.value = tz.zones
}

async function loadVersion() {
  version.value = (await api.health()).version
}

async function loadSettings() {
  const tasks: [string, () => Promise<void>][] = [
    ['proxy', refreshProxy],
    ['timezone', loadTimezone],
  ]
  await Promise.all(
    tasks.map(async ([name, load]) => {
      try {
        await load()
      } catch (e: any) {
        toast.add({
          title: `Could not load ${name} settings`,
          description: e.message,
          color: 'error',
          icon: 'i-lucide-circle-alert',
        })
      }
    }),
  )
  await loadVersion().catch(() => {})
}

const applyProxy = () =>
  run('proxy', async () => {
    const saved: string[] = []
    let failure: any
    try {
      await api.setDomain(domain.value)
      saved.push('domain')
      await api.setBind(bind.value)
      saved.push('bind')
      await api.setTLS({ tls: tls.value, email: email.value, acmeStaging: acmeStaging.value })
      saved.push('tls')
    } catch (e: any) {
      failure = e
    } finally {
      await refreshProxy().catch(() => {})
    }
    if (saved.length < 3) {
      throw new Error(
        'saved ' +
          (saved.length ? saved.join(', ') : 'nothing') +
          '; the rest failed: ' +
          (failure?.message ?? 'unknown error'),
      )
    }
    return 'Proxy running on ' + bind.value + ':' + port.value + ' with TLS ' + tls.value + '.'
  })

const saveTimezone = () =>
  run('timezone', async () => {
    const result = await api.setTimezone(timezone.value)
    tzConfigured.value = true
    timezone.value = result.timezone
    return 'Timezone set to ' + result.timezone + '.'
  })

const refreshStore = () =>
  run('store', async () => {
    const res = await api.update()
    updates.value = res.updates ?? []
    return updates.value.length
      ? updates.value.length + ' update(s) available.'
      : 'All apps are up to date.'
  })

const checkVersion = () =>
  run('check', async () => {
    const res = await api.checkPodmeUpdate()
    version.value = res.version
    latest.value = res.updateAvailable ? res.latest : ''
    return res.updateAvailable ? 'Podme ' + res.latest + ' is available.' : 'Podme is up to date.'
  })

async function waitForVersion(target: string) {
  const deadline = Date.now() + 30000
  let lastError: any
  while (Date.now() < deadline) {
    let failure: string | null = null
    try {
      const status = await api.podmeUpdateStatus()
      if (status.state === 'failed') failure = status.message || 'Podme update failed'
    } catch {
      // The server is restarting; the health probe below retries.
    }
    if (failure) throw new Error(failure)
    try {
      const health = await api.health()
      if (health.version === target) return
      lastError = new Error(`podmecli-serve reports ${health.version}, waiting for ${target}`)
    } catch (e) {
      lastError = e
    }
    await new Promise((resolve) => setTimeout(resolve, 500))
  }
  throw lastError ?? new Error('Timed out waiting for podmecli-serve to restart')
}

const upgrade = () =>
  run('upgrade', async () => {
    const target = latest.value
    const res = await api.upgradePodme()
    latest.value = ''
    if (!res.updated) return 'Podme is already up to date.'
    const next = res.to ?? target
    if (next) await waitForVersion(next)
    version.value = next || version.value
    setTimeout(() => window.location.reload(), 600)
    return 'Updated to ' + res.to + '.'
  })

const leftoverWarning = (items: { volume: string; destination?: string }[] | null | undefined) => {
  if (!items?.length) return ''
  return (
    ' Leftover rollback volumes were kept: ' +
    items
      .map((item) =>
        item.destination ? item.volume + ' (old ' + item.destination + ')' : item.volume,
      )
      .join(', ') +
    '.'
  )
}

const exportBackup = () =>
  run('export', async () => {
    const res = await api.backupExport()
    const stopped = res.stopped?.length ?? 0
    return (
      'Exported ' +
      res.volumes +
      ' volume(s) and the settings of ' +
      (res.apps?.length ?? 0) +
      ' app(s).' +
      (stopped ? ' ' + stopped + ' app(s) left stopped.' : '') +
      leftoverWarning(res.leftovers)
    )
  })

const importBackup = () =>
  run('import', async () => {
    const res = await api.backupImport(importPath.value)
    const stopped = res.stopped?.length ?? 0
    return (
      'Imported ' +
      (res.imported?.length ?? 0) +
      ' volume(s) and the settings of ' +
      (res.apps?.length ?? 0) +
      ' app(s). Reinstall them to recreate their units.' +
      (stopped ? ' ' + stopped + ' app(s) left stopped.' : '') +
      leftoverWarning(res.leftovers)
    )
  })

function armPurge() {
  purgeInput.value = ''
  purgeArmed.value = true
}

function disarmPurge() {
  purgeInput.value = ''
  purgeArmed.value = false
}

const purge = () =>
  run('purge', async () => {
    await api.purge()
    disarmPurge()
    return 'Volumes purged.'
  })

watch(open, (isOpen) => {
  if (!isOpen) return
  purgeArmed.value = false
  purgeInput.value = ''
  loadSettings()
})
</script>
