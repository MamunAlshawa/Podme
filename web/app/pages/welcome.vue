<template>
  <div class="flex min-h-screen items-center justify-center bg-default p-4">
    <UCard class="w-full max-w-md">
      <template #header>
        <div class="flex items-center gap-2">
          <UIcon name="i-lucide-clock" class="size-6 text-primary" />
          <span class="font-semibold">Choose a timezone</span>
        </div>
      </template>

      <form class="space-y-4" @submit.prevent="save">
        <AlphaWarning />

        <p class="text-sm text-muted">
          Every app installed from now on runs in this timezone. You can change it later in
          Settings; apps already installed keep theirs until reinstalled.
        </p>

        <UFormField label="Timezone">
          <TimezonePicker
            v-model="timezone"
            :items="zones"
            :placeholder="suggested"
            :disabled="busy || !zones.length"
          />
        </UFormField>

        <UAlert v-if="error" color="error" variant="subtle" :title="error" />

        <UButton type="submit" block :loading="busy" :disabled="!timezone || !zones.length">
          Continue
        </UButton>
      </form>
    </UCard>
  </div>
</template>

<script setup lang="ts">
const api = useApi()
const { status } = useAuth()

const timezone = ref('')
const suggested = ref('Etc/UTC')
const zones = ref<string[]>([])
const error = ref('')
const busy = ref(false)

onMounted(async () => {
  try {
    const tz = await api.timezone()
    zones.value = tz.zones
    suggested.value = tz.suggested
    timezone.value = tz.suggested
  } catch (err: any) {
    error.value = err.message
  }
})

async function save() {
  busy.value = true
  error.value = ''
  try {
    await api.setTimezone(timezone.value)
    if (status.value) status.value.timezoneSet = true
    await navigateTo('/')
  } catch (err: any) {
    error.value = err.message
  } finally {
    busy.value = false
  }
}
</script>
