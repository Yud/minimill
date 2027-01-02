import { computed, onMounted, onUnmounted, ref, watch, type Ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api, type ImportPreview, type Project } from './api'

export function useImportCatalog(
  kind: 'workflow' | 'agent',
  project: Ref<string>,
  projects: Ref<Project[]>,
  ready: Ref<boolean>,
  activeTab: Ref<string>,
  /** Keeps the chosen source; without it, the page's address does. */
  picked?: Ref<string>,
) {
  const route = useRoute()
  const router = useRouter()
  const sources = computed(() => [
    { label: 'Built-in', value: 'builtin' },
    ...projects.value.filter((p) => p.id !== project.value && !p.broken)
      .sort((a, b) => a.name.localeCompare(b.name)).map((p) => ({ label: p.name, value: p.id })),
  ])
  const source = computed({
    get: () => sources.value.find((s) => s.value === (picked ? picked.value : route.query.source))?.value ?? 'builtin',
    set: (value) => {
      if (picked) picked.value = value
      else void router.push({ query: { ...route.query, source: value } })
    },
  })
  function navigateTab(tab: string | number) {
    void router.push({ query: { ...route.query, project: project.value, tab: String(tab),
      source: tab === 'import' ? source.value : undefined, importTab: undefined } })
  }

  const catalog = ref<ImportPreview>()
  const catalogError = ref('')
  const listing = ref(false)
  let latest = 0
  async function loadCatalog() {
    const request = ++latest // an older answer that comes late is dropped
    if (activeTab.value !== 'import' || !project.value || !ready.value) return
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
  watch([activeTab, project, source, ready], () => {
    catalog.value = undefined
    catalogError.value = ''
    listing.value = activeTab.value === 'import' && !!project.value
    void loadCatalog()
  }, { immediate: true })
  // Files change outside Minimill: look again when you come back. The list
  // stays on screen meanwhile, and so does an import dialog you have open.
  const onFocus = () => void loadCatalog()
  onMounted(() => window.addEventListener('focus', onFocus))
  onUnmounted(() => {
    latest++
    window.removeEventListener('focus', onFocus)
  })
  return { sources, source, navigateTab, catalog, catalogError, listing }
}
