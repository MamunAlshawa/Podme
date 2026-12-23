<template>
  <div class="space-y-4">
    <div v-if="declaredFields.length" class="space-y-3">
      <div>
        <p class="text-sm font-medium">Environment</p>
        <p class="text-xs text-muted">Optional settings for this app.</p>
      </div>
      <div v-for="field in declaredFields" :key="field.key" class="space-y-1">
        <div class="flex flex-wrap items-center gap-2">
          <label class="text-sm font-medium" :for="`env-${field.key}`">{{ field.label }}</label>
          <code class="text-xs text-muted">{{ field.key }}</code>
        </div>
        <p v-if="field.description" class="text-xs text-muted">{{ field.description }}</p>
        <UInput
          :id="`env-${field.key}`"
          :model-value="declaredValues[field.key] ?? ''"
          class="w-full"
          @update:model-value="updateDeclared(field.key, $event)"
        />
      </div>
    </div>

    <div v-if="allowCustom" class="space-y-2">
      <div class="flex items-center justify-between gap-3">
        <div>
          <p class="text-sm font-medium">Custom environment</p>
          <p class="text-xs text-muted">
            Extra KEY=value variables. Managed secrets and service settings cannot be changed.
          </p>
        </div>
        <UButton
          icon="i-lucide-plus"
          label="Add variable"
          size="xs"
          color="neutral"
          variant="soft"
          :disabled="busy"
          @click="addRow"
        />
      </div>
      <p v-if="!customRows.length" class="text-xs text-muted">No custom variables.</p>
      <div
        v-for="(row, index) in customRows"
        :key="row.original ?? `new-${index}`"
        class="flex flex-col gap-2 sm:flex-row sm:items-start"
      >
        <UInput
          :model-value="row.key"
          :disabled="!!row.original"
          placeholder="KEY"
          aria-label="Environment key"
          class="font-mono sm:w-48"
          @update:model-value="updateRowKey(index, $event)"
        />
        <UInput
          :model-value="row.value"
          placeholder="value"
          aria-label="Environment value"
          class="flex-1 font-mono"
          @update:model-value="updateRowValue(index, $event)"
        />
        <UButton
          icon="i-lucide-trash-2"
          color="error"
          variant="ghost"
          size="sm"
          aria-label="Remove variable"
          title="Remove variable"
          :disabled="busy"
          @click="removeRow(index)"
        />
      </div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import type { EnvField } from '~/composables/useApi'

interface CustomRow {
  original?: string
  key: string
  value: string
}

const props = withDefaults(
  defineProps<{
    fields: EnvField[]
    modelValue: Record<string, string>
    allowCustom?: boolean
    busy?: boolean
  }>(),
  { allowCustom: false, busy: false },
)

const emit = defineEmits<{
  'update:modelValue': [value: Record<string, string>]
}>()

const declaredFields = computed(() => props.fields.filter((field) => !field.custom))
const savedCustomFields = computed(() => props.fields.filter((field) => field.custom))
const declaredValues = ref<Record<string, string>>({})
const customRows = ref<CustomRow[]>([])

function reset() {
  const declared: Record<string, string> = {}
  for (const field of declaredFields.value) {
    declared[field.key] = props.modelValue[field.key] ?? field.value ?? ''
  }
  declaredValues.value = declared
  customRows.value = savedCustomFields.value.map((field) => ({
    original: field.key,
    key: field.key,
    value: props.modelValue[field.key] ?? field.value ?? '',
  }))
}

watch(
  () => props.fields,
  () => reset(),
  { immediate: true },
)

function emitValues() {
  const out: Record<string, string> = {}
  for (const field of declaredFields.value) {
    out[field.key] = declaredValues.value[field.key] ?? ''
  }
  for (const field of savedCustomFields.value) {
    if (!customRows.value.some((row) => row.original === field.key)) {
      out[field.key] = ''
    }
  }
  for (const row of customRows.value) {
    const key = row.key.trim()
    if (key) out[key] = row.value
  }
  emit('update:modelValue', out)
}

function updateDeclared(key: string, value: string | number) {
  declaredValues.value = { ...declaredValues.value, [key]: String(value) }
  emitValues()
}

function addRow() {
  customRows.value = [...customRows.value, { key: '', value: '' }]
}

function removeRow(index: number) {
  customRows.value = customRows.value.filter((_, i) => i !== index)
  emitValues()
}

function updateRowKey(index: number, value: string | number) {
  customRows.value = customRows.value.map((row, i) =>
    i === index ? { ...row, key: String(value) } : row,
  )
  emitValues()
}

function updateRowValue(index: number, value: string | number) {
  customRows.value = customRows.value.map((row, i) =>
    i === index ? { ...row, value: String(value) } : row,
  )
  emitValues()
}
</script>
