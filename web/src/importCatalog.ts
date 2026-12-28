import { computed, ref, watch, type Ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api, type ImportPreview, type Project } from './api'

export function useImportCatalog(
  kind: 'workflow' | 'agent',
  project: Ref<string>,
  projects: Ref<Project[]>,
  ready: Ref<boolean>,
  activeTab: Ref<string>,
) {
  const route = useRoute()
  const router = useRouter()
  const sources = computed(() => [
    { label: 'Built-in', value: 'builtin' },
    ...projects.value.filter((p) => p.id !== project.value && !p.broken)
      .sort((a, b) => a.name.localeCompare(b.name)).map((p) => ({ label: p.name, value: p.id })),
  ])
  const source = computed({
    get: () => sources.value.find((s) => s.value === route.query.source)?.value ?? 'builtin',
    set: (value) => void router.push({ query: { ...route.query, source: value } }),
  })
  function navigateTab(tab: string | number) {
    void router.push({ query: { ...route.query, project: project.value, tab: String(tab),
      source: tab === 'import' ? source.value : undefined, importTab: undefined } })
  }

  const catalog = ref<ImportPreview>()
  const catalogError = ref('')
  const listing = ref(false)
  const refreshCatalog = ref(0)
  watch([activeTab, project, source, refreshCatalog, ready], async ([tab, destination, origin, , loaded], _, onCleanup) => {
    catalog.value = undefined
    catalogError.value = ''
    listing.value = tab === 'import' && !!destination
    if (!listing.value || !loaded) return
    let active = true
    onCleanup(() => { active = false })
    try {
      const { data } = await api.previewImport(destination, { source: origin, kind, name: '' })
      if (active) catalog.value = data
    } catch (e) {
      if (active) catalogError.value = e instanceof Error ? e.message : String(e)
    } finally {
      if (active) listing.value = false
    }
  }, { immediate: true })
  return { sources, source, navigateTab, catalog, catalogError, listing, refreshCatalog }
}
