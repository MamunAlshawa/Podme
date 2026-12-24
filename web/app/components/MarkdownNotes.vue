<template>
  <div class="prose prose-sm dark:prose-invert max-w-none" v-html="html" />
</template>

<script setup lang="ts">
import { marked } from 'marked'
import DOMPurify from 'dompurify'

const props = defineProps<{ value: string }>()

// Store notes come from the app manifest, but a compromised store repository
// would otherwise ship script tags straight into the dashboard. Forms and
// inputs are also blocked so notes cannot render a credential-phishing form.
const html = computed(() =>
  props.value
    ? DOMPurify.sanitize(marked.parse(props.value, { gfm: true }), {
        FORBID_TAGS: [
          'form',
          'input',
          'button',
          'textarea',
          'select',
          'option',
          'optgroup',
          'fieldset',
          'legend',
          'style',
          'link',
          'meta',
          'base',
          'iframe',
          'object',
          'embed',
          'applet',
          'template',
        ],
        FORBID_ATTR: [
          'action',
          'formaction',
          'method',
          'enctype',
          'style',
          'srcdoc',
          'ping',
          'autofocus',
          'name',
          'value',
          'placeholder',
          'checked',
          'selected',
          'disabled',
          'readonly',
          'required',
          'multiple',
          'novalidate',
        ],
        ALLOW_DATA_ATTR: false,
      })
    : '',
)
</script>
