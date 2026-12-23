<template>
  <div class="flex min-h-screen items-center justify-center bg-default p-4">
    <UCard class="w-full max-w-sm">
      <template #header>
        <div class="flex items-center gap-2">
          <img src="/logo.svg" alt="" class="size-8 rounded-md" width="32" height="32" />
          <span class="font-semibold">PodmeCli</span>
        </div>
      </template>

      <AlphaWarning class="mb-4" />

      <UAlert
        v-if="!status"
        color="warning"
        variant="subtle"
        icon="i-lucide-wifi-off"
        title="Cannot reach the server"
        description="Check that the podmecli-serve service is running, then reload the page."
      />

      <UAlert
        v-else-if="!status.passwordSet"
        color="warning"
        variant="subtle"
        icon="i-lucide-key-round"
        title="Password not set"
        description="Run 'podmecli config set-password' from a terminal, then reload this page."
      />

      <form v-else class="space-y-4" @submit.prevent="submit">
        <p class="text-sm text-muted">Sign in to manage your apps.</p>

        <UFormField label="Password">
          <UInput
            v-model="password"
            type="password"
            autocomplete="current-password"
            autofocus
            class="w-full"
          />
        </UFormField>

        <UAlert v-if="error" color="error" variant="subtle" :title="error" />

        <UButton type="submit" block :loading="busy">Sign in</UButton>
      </form>
    </UCard>
  </div>
</template>

<script setup lang="ts">
const { status } = useAuth()
const api = useApi()

const password = ref('')
const error = ref('')
const busy = ref(false)

async function submit() {
  error.value = ''

  // Without a resolved status we cannot tell whether sign-in is possible.
  if (!status.value?.passwordSet) return

  busy.value = true
  try {
    status.value = await api.login(password.value)
    await navigateTo(status.value?.timezoneSet ? '/' : '/welcome')
  } catch (err: any) {
    error.value = err.message
  } finally {
    busy.value = false
  }
}
</script>
