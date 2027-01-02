import { computed, onMounted, onUnmounted, ref, watch, type Ref } from 'vue'
import { api, type ImportPreview, type Project } from './api'

/** What an import dialog lists, and the source chosen there. */
export function useImportCatalog(
  kind: 'workflow' | 'agent',
  project: Ref<string>,
  projects: Ref<Project[]>,
  ready: Ref<boolean>,
  /** The import dialog is open. */
  open: Ref<boolean>,
) {
  const sources = computed(() => [
    { label: 'Built-in', value: 'builtin' },
    ...projects.value.filter((p) => p.id !== project.value && !p.broken)
      .sort((a, b) => a.name.localeCompare(b.name)).map((p) => ({ label: p.name, value: p.id })),
  ])
  const picked = ref('builtin')
  const source = computed({
    get: () => sources.value.find((s) => s.value === picked.value)?.value ?? 'builtin',
    set: (value) => (picked.value = value),
  })
  watch(open, (isOpen) => isOpen && (picked.value = 'builtin'), { flush: 'sync' })

  const catalog = ref<ImportPreview>()
  const catalogError = ref('')
  const listing = ref(false)
  let latest = 0
  async function loadCatalog() {
    const request = ++latest // an older answer that comes late is dropped
    if (!open.value || !project.value || !ready.value) return
    try {
      const { data } = await api.previewImport(project.value, { source: source.value, kind, name: '' })
      if (request !== latest) return
      catalog.value = data
      catalogError.value = ''
    } catch (e) {
      if (request === latest) catalogError.value = e instanceof Error ? e.message : String(e)
    } finally {
      if (request === latest) listing.value = false
    }
  }
  watch([open, project, source, ready], () => {
    catalog.value = undefined
    catalogError.value = ''
    listing.value = open.value && !!project.value
    void loadCatalog()
  }, { immediate: true })
  // Files change outside Minimill: look again when you come back. The list
  // stays on screen meanwhile, and so does a confirmation you have open.
  const onFocus = () => void loadCatalog()
  onMounted(() => window.addEventListener('focus', onFocus))
  onUnmounted(() => {
    latest++
    window.removeEventListener('focus', onFocus)
  })
  return { sources, source, catalog, catalogError, listing }
}
