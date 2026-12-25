<template>
  <UCard>
    <template #header>
      <div class="flex items-center justify-between gap-3">
        <div class="flex items-center gap-2">
          <UIcon name="i-lucide-activity" class="size-5 text-primary" />
          <h2 class="font-medium">Resources</h2>
        </div>
        <div class="flex items-center gap-2">
          <span v-if="updated" class="text-xs text-muted">Updated {{ updated }}</span>
          <UButton
            icon="i-lucide-refresh-cw"
            size="xs"
            color="neutral"
            variant="ghost"
            :loading="busy"
            aria-label="Refresh resources"
            @click="load"
          />
        </div>
      </div>
    </template>

    <UAlert v-if="error" color="error" variant="subtle" :title="error" class="mb-3" />

    <div class="grid gap-4 sm:grid-cols-2 lg:grid-cols-4">
      <div>
        <div class="flex items-center justify-between gap-2">
          <span class="flex items-center gap-1.5 text-xs text-muted">
            <UIcon name="i-lucide-cpu" class="size-4 text-primary" />
            CPU
          </span>
          <span class="text-lg font-semibold tabular-nums">{{
            percent(snapshot?.cpuPercent)
          }}</span>
        </div>
        <div class="mt-2 h-1.5 overflow-hidden rounded-full bg-elevated">
          <div
            class="h-full rounded-full bg-primary"
            :style="{ width: width(snapshot?.cpuPercent) }"
          />
        </div>
        <p class="mt-1.5 text-xs text-muted">System-wide average</p>
      </div>

      <div>
        <div class="flex items-center justify-between gap-2">
          <span class="flex items-center gap-1.5 text-xs text-muted">
            <UIcon name="i-lucide-memory-stick" class="size-4 text-secondary" />
            Memory
          </span>
          <span class="text-lg font-semibold tabular-nums">{{
            percent(snapshot?.memory.percent)
          }}</span>
        </div>
        <div class="mt-2 h-1.5 overflow-hidden rounded-full bg-elevated">
          <div
            class="h-full rounded-full bg-secondary"
            :style="{ width: width(snapshot?.memory.percent) }"
          />
        </div>
        <p class="mt-1.5 text-xs text-muted">{{ usedTotal(snapshot?.memory) }}</p>
      </div>

      <div>
        <div class="flex items-center justify-between gap-2">
          <span class="flex items-center gap-1.5 text-xs text-muted">
            <UIcon name="i-lucide-hard-drive" class="size-4 text-warning" />
            Disk
          </span>
          <span class="text-lg font-semibold tabular-nums">{{
            percent(snapshot?.disk.percent)
          }}</span>
        </div>
        <div class="mt-2 h-1.5 overflow-hidden rounded-full bg-elevated">
          <div
            class="h-full rounded-full bg-accent"
            :style="{ width: width(snapshot?.disk.percent) }"
          />
        </div>
        <p class="mt-1.5 text-xs text-muted">{{ usedTotal(snapshot?.disk) }} on /</p>
      </div>

      <div>
        <span class="flex items-center gap-1.5 text-xs text-muted">
          <UIcon name="i-lucide-network" class="size-4 text-primary" />
          Network
        </span>
        <div class="mt-2 grid grid-cols-2 gap-3">
          <div>
            <p class="flex items-center gap-1 text-xs text-muted">
              <UIcon name="i-lucide-arrow-down" class="size-3" />
              Down
            </p>
            <p class="text-lg font-semibold tabular-nums">
              {{ rate(snapshot?.network.rxBytesPerSec) }}
            </p>
            <p class="text-xs text-muted">{{ bytes(snapshot?.network.rxTotalBytes) }}</p>
          </div>
          <div>
            <p class="flex items-center gap-1 text-xs text-muted">
              <UIcon name="i-lucide-arrow-up" class="size-3" />
              Up
            </p>
            <p class="text-lg font-semibold tabular-nums">
              {{ rate(snapshot?.network.txBytesPerSec) }}
            </p>
            <p class="text-xs text-muted">{{ bytes(snapshot?.network.txTotalBytes) }}</p>
          </div>
        </div>
      </div>
    </div>
  </UCard>
</template>

<script setup lang="ts">
import { shallowRef } from 'vue'
import type { ResourceUsage, ResourceSnapshot } from '~/composables/useApi'

const api = useApi()

const snapshot = shallowRef<ResourceSnapshot | null>(null)
const error = shallowRef('')
const busy = shallowRef(false)
let timer: ReturnType<typeof setInterval> | undefined

const updated = computed(() => {
  if (!snapshot.value?.sampledAt) return ''
  return new Date(snapshot.value.sampledAt).toLocaleTimeString()
})

async function load() {
  if (busy.value) return
  busy.value = true
  try {
    snapshot.value = await api.resources()
    error.value = ''
  } catch (e: any) {
    error.value = e.message
  } finally {
    busy.value = false
  }
}

function percent(value?: number) {
  if (value === undefined || value === null) return '—'
  return value.toFixed(1) + '%'
}

function width(value?: number) {
  return Math.min(100, Math.max(0, value ?? 0)) + '%'
}

function bytes(value?: number) {
  if (value === undefined || value === null) return '—'
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB']
  let size = value
  let unit = 0
  while (size >= 1024 && unit < units.length - 1) {
    size /= 1024
    unit++
  }
  const digits = unit === 0 ? 0 : size >= 100 ? 0 : 1
  return size.toFixed(digits) + ' ' + units[unit]
}

function rate(value?: number) {
  if (value === undefined || value === null) return '—'
  return bytes(value) + '/s'
}

function usedTotal(usage?: ResourceUsage) {
  if (!usage) return '—'
  return bytes(usage.usedBytes) + ' of ' + bytes(usage.totalBytes) + ' used'
}

onMounted(() => {
  load()
  timer = setInterval(load, 2000)
})

onBeforeUnmount(() => {
  if (timer) clearInterval(timer)
})
</script>
