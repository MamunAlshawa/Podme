export function useAction() {
  const toast = useToast()
  const busy = ref(false)
  const action = ref('')

  async function run(name: string, fn: () => Promise<string>) {
    busy.value = true
    action.value = name
    try {
      toast.add({ title: await fn(), color: 'success', icon: 'i-lucide-check' })
    } catch (e: unknown) {
      toast.add({
        title: 'Request failed',
        description: e instanceof Error ? e.message : String(e),
        color: 'error',
        icon: 'i-lucide-circle-alert',
      })
    } finally {
      busy.value = false
      action.value = ''
    }
  }

  return { busy, action, run }
}
