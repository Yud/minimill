<script setup lang="ts">
// Home's History tab: notifications you answered or dismissed, or that
// closed with their run, newest first.
import { computed, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { api, type InboxItem, type Run } from '../api'
import { runLabel } from '../format'
import { closedWords, kindLabel, pastItems } from '../home'
import { useKept } from '../kept'
import { useLive } from '../live'
import { pageFrom, pageOf } from '../pages'
import CutText from './CutText.vue'
import Pager from './Pager.vue'
import StatusBadge from './StatusBadge.vue'
import Tip from './Tip.vue'
import When from './When.vue'

const props = defineProps<{ project?: string }>()
const route = useRoute()
const router = useRouter()

const runs = useKept<Run[]>('history.runs', [])
const items = useKept<InboxItem[]>('history.items', [])
const loaded = useKept('history.loaded', false)
const { error } = useLive(async () => {
  const [r, i] = await Promise.all([api.runs(), api.inbox()])
  runs.value = r.data
  items.value = i.data
  loaded.value = true
  return Math.min(r.lastEvent, i.lastEvent)
})
const past = computed(() => pastItems(runs.value, items.value, props.project))
// The page is in the address, so Back from a run returns to it.
const shown = computed(() => pageOf(past.value, pageFrom(route.query.page)))
const goToPage = (p: number) => router.replace({ query: { ...route.query, page: p > 1 ? String(p) : undefined } })
watch(() => props.project, () => void goToPage(1))
const to = (item: InboxItem) => `/runs/${encodeURIComponent(item.run)}#inbox-${item.id}`
const words = (item: InboxItem) => item.body?.question ?? item.title
</script>

<template>
  <p v-if="error" class="banner bad">Couldn't load: {{ error }}</p>
  <Pager :page="shown.page" :total="past.length" @update:page="goToPage">
    <div v-if="loaded" class="card table-scroll">
      <p v-if="!past.length" class="empty">No past notifications</p>
      <table v-else class="history">
        <thead>
          <tr><th>Time</th><th>Type</th><th class="what">Notification</th><th>Workflow · project</th><th>Result</th></tr>
        </thead>
        <tbody>
          <tr v-for="{ item, run } in shown.items" :key="item.id" @click="router.push(to(item))">
            <td class="faint when"><When :at="item.created_at" /></td>
            <td><StatusBadge :status="item.kind === 'failed' ? 'failed' : 'closed'" :label="kindLabel[item.kind]" /></td>
            <td class="what">
              <Tip :text="words(item)"><RouterLink class="run-title-link clamp" :to="to(item)" @click.stop>{{ words(item) }}</RouterLink></Tip>
              <div class="faint"><CutText mono :text="run ? runLabel(run) : item.run" /></div>
            </td>
            <td>{{ run ? `${run.workflow} · ${run.project_name || run.project}` : '' }}</td>
            <td class="result"><Tip :text="closedWords(item)"><span class="clamp">{{ closedWords(item) }}</span></Tip></td>
          </tr>
        </tbody>
      </table>
    </div>
  </Pager>
</template>

<style scoped>
.history {
  width: 100%;
  border-collapse: collapse;
}
.history th {
  text-align: left;
  font-weight: 500;
  color: var(--text-2);
  padding: var(--space-3) var(--space-4);
  border-bottom: 1px solid var(--border);
}
.history td {
  padding: var(--space-3) var(--space-4);
  border-top: 1px solid var(--border);
  vertical-align: top;
}
.history tbody tr:hover,
.history tbody tr:focus-within {
  background: var(--hover);
  cursor: pointer;
}
.when {
  white-space: nowrap;
}
.what {
  width: 40%;
  max-width: 360px;
  overflow-wrap: anywhere;
}
.result {
  min-width: 120px;
  overflow-wrap: break-word;
}
.clamp {
  display: -webkit-box;
  -webkit-box-orient: vertical;
  -webkit-line-clamp: 2;
  overflow: hidden;
}
</style>
