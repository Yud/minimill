<script setup lang="ts">
// Run history: every run, newest first, filtered by project,
// workflow and status, kept live. A past run opens to the same run view as
// a live one.
import When from '../components/When.vue'
import { computed, ref, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api, type Project, type Run } from '../api'
import PageHeader from '../components/PageHeader.vue'
import Pager from '../components/Pager.vue'
import Tip from '../components/Tip.vue'
import CutText from '../components/CutText.vue'
import StatusBadge from '../components/StatusBadge.vue'
import SelectBox from '../components/SelectBox.vue'
import { errorWords, readable, runLabel, shownStatus, took } from '../format'
import { useKept } from '../kept'
import { useLive } from '../live'
import { pageFrom, pageOf } from '../pages'
import { knownProjects, projectID } from '../project'

const route = useRoute()
const router = useRouter()
const q = (k: string) => (typeof route.query[k] === 'string' ? (route.query[k] as string) : '')

const project = ref(q('project'))
const workflow = ref(q('workflow'))
const status = ref(q('status'))
const search = ref(q('q'))
// Each choice of filters has its own list.
const filters = () => JSON.stringify([project.value, workflow.value, status.value])
const loaded = useKept('runs.loaded', false, filters)
const runs = useKept<Run[]>('runs', [], filters)
const projects = ref<Project[]>(knownProjects.value)
const workflowNames = useKept<string[]>('runs.workflows', [])
let gotProjects = false

const statuses = ['queued', 'running', 'waiting', 'succeeded', 'failed', 'aborted', 'cancelled']

const { error, reload } = useLive(async () => {
  const [r, p] = await Promise.all([
    api.runs({ project: project.value, workflow: workflow.value, status: status.value }),
    gotProjects ? Promise.resolve(undefined) : api.projects(),
  ])
  loaded.value = true
  runs.value = r.data
  if (p) {
    gotProjects = true
    projects.value = p.data
    project.value = projectID(project.value, p.data) // a link from before ids names it by name
  }
  // Workflows to filter by: the ones runs used, so old ones stay findable.
  const names = new Set([...workflowNames.value, ...r.data.map((x) => x.workflow)])
  workflowNames.value = [...names].sort()
  return r.lastEvent
})

// The page is in the address, so Back from a run returns to it. A new
// filter starts from the first page.
const matches = computed(() => {
  const term = search.value.trim().toLowerCase()
  return term ? runs.value.filter(run => runLabel(run).toLowerCase().includes(term)) : runs.value
})
const shown = computed(() => pageOf(matches.value, pageFrom(route.query.page)))
const goToPage = (p: number) => router.replace({ query: { ...route.query, page: p > 1 ? String(p) : undefined } })

watch(() => q('q'), value => { search.value = value })
watch([project, workflow, status, search], () => {
  const query: Record<string, string> = {}
  if (project.value) query.project = project.value
  if (workflow.value) query.workflow = workflow.value
  if (status.value) query.status = status.value
  if (search.value) query.q = search.value
  const changed = ['project', 'workflow', 'status', 'q'].some(key => q(key) !== (query[key] ?? ''))
  if (changed) void router.replace({ query })
})

const filtered = computed(() => !!(project.value || workflow.value || status.value || search.value))
const goTo = (id: string) => router.push(`/runs/${encodeURIComponent(id)}`)
</script>

<template>
  <div class="page">
    <PageHeader title="Runs">
      <template #actions>
        <SelectBox v-model="project" aria-label="Project" :options="[{ value: '', label: 'All projects' }, ...projects.map((p) => ({ value: p.id, label: p.name }))]" />
        <SelectBox v-model="workflow" aria-label="Workflow" :options="[{ value: '', label: 'All workflows' }, ...workflowNames.map((w) => ({ value: w, label: w }))]" />
        <SelectBox v-model="status" aria-label="Status" :options="[{ value: '', label: 'Any status' }, ...statuses.map((s) => ({ value: s, label: readable(s) }))]" />
        <button v-if="filtered" class="quiet" @click="(project = ''), (workflow = ''), (status = ''), (search = '')">Clear</button>
      </template>
    </PageHeader>

    <input v-model="search" class="run-search" type="search" aria-label="Find a run" placeholder="Find a run" />
    <p v-if="error" class="banner bad">Couldn't load runs: {{ error }} <button @click="reload()">Retry</button></p>

    <Pager v-if="loaded || !error" :page="shown.page" :total="matches.length" @update:page="goToPage">
      <div class="card table-scroll">
        <p v-if="!loaded" class="empty loading">Loading runs…</p>
        <p v-else-if="!matches.length && !error" class="empty">{{ filtered ? 'No runs match.' : 'No runs yet.' }}</p>
        <table v-else-if="matches.length" class="runs">
          <thead>
            <tr>
              <th>Work</th>
              <th>Status</th>
              <th>Result</th>
              <th>Started</th>
              <th class="num">Duration</th>
            </tr>
          </thead>
          <tbody>
            <tr v-for="r in shown.items" :key="r.id" @click="goTo(r.id)">
              <td class="work">
                <RouterLink class="run-title-link" :to="`/runs/${encodeURIComponent(r.id)}`" @click.stop><CutText :text="runLabel(r)" /></RouterLink>
                <div class="where">{{ r.workflow }} · {{ r.project_name || r.project }}</div>
              </td>
              <td><StatusBadge :status="shownStatus(r)" /></td>
              <td class="result">
                <Tip :text="r.error && !r.outcome ? r.error : undefined">
                  <span class="clip">{{ r.outcome ? readable(r.outcome) : r.error ? errorWords(r.error) : '' }}</span>
                </Tip>
              </td>
              <td class="faint when"><When :at="r.started_at ?? r.created_at" /></td>
              <td class="num tnum">{{ took(r.started_at ?? r.created_at, r.ended_at) }}</td>
            </tr>
          </tbody>
        </table>
      </div>
    </Pager>
  </div>
</template>

<style scoped>
/* Only when it takes a while: shown for a moment, it would flicker. */
.loading {
  animation: show 0s 0.4s both;
}
@keyframes show {
  from {
    visibility: hidden;
  }
}
.runs {
  width: 100%;
  border-collapse: collapse;
}
.runs th {
  text-align: left;
  font-weight: 500;
  color: var(--text-2);
  padding: var(--space-3) var(--space-4);
  border-bottom: 1px solid var(--border);
}
.runs td {
  padding: var(--space-3) var(--space-4);
  border-top: 1px solid var(--border);
  vertical-align: top;
}
.runs tbody tr {
  cursor: pointer;
}
.runs tbody tr:hover td,
.runs tbody tr:focus-within td {
  background: var(--hover);
}
.runs .num {
  text-align: right;
}
.result {
  max-width: 360px;
}
.work {
  width: 40%;
  max-width: 24rem;
}
.run-search {
  width: min(100%, 24rem);
  margin-bottom: var(--space-4);
}
.where {
  margin-top: var(--space-1);
  font-size: var(--text-sm);
  color: var(--muted);
  overflow-wrap: anywhere;
}
.clip {
  display: block;
  overflow: hidden;
  text-overflow: ellipsis;
  white-space: nowrap;
}
.when {
  white-space: nowrap;
}
</style>
