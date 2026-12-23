<template>
  <div class="prose prose-sm dark:prose-invert max-w-none" v-html="html" />
</template>

<script setup lang="ts">
import { marked } from 'marked'
import DOMPurify from 'dompurify'

const props = defineProps<{ value: string }>()

// Store notes come from the app manifest, but a compromised store repository
// would otherwise ship script tags straight into the dashboard.
const html = computed(() => (props.value ? DOMPurify.sanitize(marked.parse(props.value, { gfm: true })) : ''))
</script>
