<template>
  <USelectMenu
    :model-value="modelValue"
    :items="items"
    :placeholder="placeholder"
    :search-input="{ placeholder: 'Search timezones' }"
    class="w-full"
    :disabled="disabled"
    @update:model-value="emit('update:modelValue', $event)"
  />
</template>

<script setup lang="ts">
defineProps<{
  modelValue: string
  items: string[]
  placeholder?: string
  disabled?: boolean
}>()

const emit = defineEmits<{ 'update:modelValue': [value: string] }>()
</script>
