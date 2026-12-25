// Short confirmations ("Copied", "Saved", "Run started"), shown by
// Toaster.vue on Reka UI's Toast.
import { ref } from 'vue'

export interface ToastMessage {
  id: number
  text: string
  tone?: 'ok' | 'bad'
}

export const toasts = ref<ToastMessage[]>([])
let next = 1

export function toast(text: string, tone?: ToastMessage['tone']) {
  toasts.value = [...toasts.value, { id: next++, text, tone }]
}

export function dismiss(id: number) {
  toasts.value = toasts.value.filter((t) => t.id !== id)
}

/** Copies text, and says so. */
export async function copyText(text: string, what = 'Copied') {
  try {
    await navigator.clipboard.writeText(text)
    toast(what)
  } catch {
    toast("Couldn't copy", 'bad')
  }
}
