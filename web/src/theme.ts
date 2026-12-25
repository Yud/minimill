// The colour theme: light, dark, or the system's (the default), chosen
// from the sidebar's theme menu and kept in this browser. index.html sets
// data-theme before the first paint, so a dark page doesn't flash light;
// this module keeps it current afterwards, following the system while
// the choice is "system".
import { computed, ref, watch } from 'vue'

export type Theme = 'light' | 'dark'
export type ThemeChoice = Theme | 'system'

export const themeKey = 'minimill-theme'

/** The theme to start with: the one you chose, or the system's. */
export function initialTheme(stored: string | null, systemDark: boolean): Theme {
  return stored === 'light' || stored === 'dark' ? stored : systemDark ? 'dark' : 'light'
}

const media = typeof window !== 'undefined' ? window.matchMedia?.('(prefers-color-scheme: dark)') : undefined
const systemDark = ref(!!media?.matches)
media?.addEventListener?.('change', (e) => (systemDark.value = e.matches))

const stored = typeof localStorage !== 'undefined' ? localStorage.getItem(themeKey) : null
/** What you chose: light, dark, or the system's. */
export const themeChoice = ref<ThemeChoice>(stored === 'light' || stored === 'dark' ? stored : 'system')
export const theme = computed<Theme>(() => initialTheme(themeChoice.value, systemDark.value))
/** Whether the page is dark now: for the parts that draw their own colours. */
export const dark = computed(() => theme.value === 'dark')

export function setTheme(choice: ThemeChoice) {
  themeChoice.value = choice
  if (typeof localStorage === 'undefined') return
  if (choice === 'system') localStorage.removeItem(themeKey)
  else localStorage.setItem(themeKey, choice)
}

watch(
  theme,
  (t) => {
    if (typeof document !== 'undefined') document.documentElement.dataset.theme = t
  },
  { immediate: true },
)
