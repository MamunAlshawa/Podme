<template>
  <div
    class="flex shrink-0 items-center justify-center overflow-hidden rounded-lg bg-black/5 ring-1 ring-black/10 dark:bg-white/10 dark:ring-white/10"
    :class="size"
  >
    <img v-if="!failed" :src="src" alt="" class="size-3/4 object-contain" @error="failed = true" />
    <UIcon v-else name="i-lucide-package" class="size-3/4 text-muted" />
  </div>
</template>

<script setup lang="ts">
// Store icons are optional: the API returns 404 for apps without one, so a
// broken image falls back to a generic package icon.
const props = withDefaults(defineProps<{ id: string; size?: string }>(), { size: 'size-10' })

const failed = ref(false)
const src = computed(() => `/api/apps/${encodeURIComponent(props.id)}/icon`)

watch(
  () => props.id,
  () => {
    failed.value = false
  },
)
</script>
