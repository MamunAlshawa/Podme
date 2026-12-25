<template>
  <UModal
    :open="open"
    @update:open="emit('update:open', $event)"
    :ui="{ content: 'sm:max-w-lg' }"
    scrollable
  >
    <template #title>
      <span class="flex items-center gap-2">
        <AppIcon v-if="app" :id="app.id" size="size-8" />
        <span>{{ app?.name }}</span>
      </span>
    </template>

    <template #body>
      <div v-if="app?.appNotes" class="mb-4">
        <MarkdownNotes :value="app.appNotes" />
      </div>

      <p v-if="loading" class="text-sm text-muted">Loading…</p>
      <p v-else-if="!rows.length" class="text-sm text-muted">
        No generated credentials for this app.
      </p>
      <div v-else class="space-y-2">
        <div v-for="row in rows" :key="row.key" class="flex items-center gap-2">
          <code class="shrink-0 font-mono text-xs text-muted">{{ row.key }}</code>
          <code
            class="min-w-0 flex-1 overflow-x-auto rounded bg-elevated px-2 py-1 font-mono text-xs"
            >{{ row.value }}</code
          >
          <UButton
            icon="i-lucide-copy"
            size="xs"
            color="neutral"
            variant="ghost"
            aria-label="Copy"
            @click="copy(row)"
          />
        </div>
      </div>
    </template>
  </UModal>
</template>

<script setup lang="ts">
import type { AppView } from '~/composables/useApi'

const props = defineProps<{ open: boolean; app: AppView | null }>()
const emit = defineEmits<{ 'update:open': [value: boolean] }>()
const api = useApi()
const toast = useToast()
const loading = ref(false)
const rows = ref<{ key: string; value: string }[]>([])

async function copy(row: { key: string; value: string }) {
  try {
    await navigator.clipboard.writeText(row.value)
    toast.add({ title: row.key + ' copied.', color: 'success', icon: 'i-lucide-check' })
  } catch {
    toast.add({ title: 'Select and copy the value.', color: 'neutral' })
  }
}

watch(
  () => [props.open, props.app?.id] as const,
  async ([open, id]) => {
    if (!open || !id) return
    loading.value = true
    rows.value = []
    try {
      const env = (await api.env(id)).env ?? {}
      rows.value = Object.entries(env)
        .sort(([a], [b]) => a.localeCompare(b))
        .map(([key, value]) => ({ key, value }))
    } catch {
      rows.value = []
    } finally {
      loading.value = false
    }
  },
)
</script>
