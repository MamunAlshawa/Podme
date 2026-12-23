<template>
  <UModal
    :open="open"
    :ui="{ content: 'sm:max-w-lg' }"
    scrollable
    @update:open="emit('update:open', $event)"
  >
    <template #title>
      <span class="flex items-center gap-2">
        <AppIcon v-if="app" :id="app.id" size="size-8" />
        <span>Options{{ app ? ` · ${app.name}` : '' }}</span>
      </span>
    </template>

    <template #description>
      Edit optional and custom environment settings. Managed secrets and generated values are automatic.
    </template>

    <template #body>
      <p v-if="loading" class="text-sm text-muted">Loading…</p>
      <p v-else-if="!fields.length && !app?.customEnv" class="text-sm text-muted">
        No editable environment settings for this app.
      </p>
      <EnvFields
        v-else
        v-model="values"
        :fields="fields"
        :allow-custom="app?.customEnv ?? false"
        :busy="saving"
      />
    </template>

    <template #footer>
      <div class="flex w-full justify-end gap-2">
        <UButton
          color="neutral"
          variant="ghost"
          label="Cancel"
          :disabled="saving"
          @click="emit('update:open', false)"
        />
        <UButton
          label="Save & apply"
          :loading="saving"
          :disabled="loading"
          @click="save"
        />
      </div>
    </template>
  </UModal>
</template>

<script setup lang="ts">
import { ref, shallowRef, watch } from 'vue'
import type { AppView, EnvField } from '~/composables/useApi'

const open = defineModel<boolean>('open', { default: false })
const props = defineProps<{ app: AppView | null }>()
const emit = defineEmits<{ saved: [] }>()

const api = useApi()
const toast = useToast()
const loading = ref(false)
const saving = ref(false)
const fields = shallowRef<EnvField[]>([])
const values = ref<Record<string, string>>({})

async function load() {
  const app = props.app
  if (!app) return
  loading.value = true
  fields.value = []
  values.value = {}
  try {
    const list = (await api.envFields(app.id)).fields ?? []
    fields.value = list
    values.value = Object.fromEntries(list.map((field) => [field.key, field.value]))
  } catch (e: any) {
    fields.value = []
    values.value = {}
    toast.add({
      title: 'Could not load options',
      description: e.message,
      color: 'error',
      icon: 'i-lucide-circle-alert',
    })
  } finally {
    loading.value = false
  }
}

async function save() {
  const app = props.app
  if (!app) return
  saving.value = true
  try {
    await api.setEnv(app.id, values.value)
    toast.add({
      title: `${app.name} options updated`,
      color: 'success',
      icon: 'i-lucide-check',
    })
    emit('update:open', false)
    emit('saved')
  } catch (e: any) {
    toast.add({
      title: `Could not update ${app.name}`,
      description: e.message,
      color: 'error',
      icon: 'i-lucide-circle-alert',
    })
  } finally {
    saving.value = false
  }
}

watch(
  () => [open.value, props.app?.id] as const,
  ([isOpen]) => {
    if (isOpen) load()
  },
)
</script>
