<template>
  <div class="space-y-3">
    <div>
      <p class="text-sm font-medium">Environment</p>
      <p class="text-xs text-muted">Optional settings for this app.</p>
    </div>
    <div v-for="field in fields" :key="field.key" class="space-y-1">
      <div class="flex flex-wrap items-center gap-2">
        <label class="text-sm font-medium" :for="`env-${field.key}`">{{ field.label }}</label>
        <code class="text-xs text-muted">{{ field.key }}</code>
      </div>
      <p v-if="field.description" class="text-xs text-muted">{{ field.description }}</p>
      <UInput
        :id="`env-${field.key}`"
        :model-value="modelValue[field.key] ?? ''"
        class="w-full"
        @update:model-value="update(field.key, $event)"
      />
    </div>
  </div>
</template>

<script setup lang="ts">
import type { EnvField } from '~/composables/useApi'

const props = defineProps<{
  fields: EnvField[]
  modelValue: Record<string, string>
}>()

const emit = defineEmits<{
  'update:modelValue': [value: Record<string, string>]
}>()

function update(key: string, value: string | number) {
  emit('update:modelValue', { ...props.modelValue, [key]: String(value) })
}
</script>
