<script setup lang="ts">
// The workflow editor's Triggers tab: what starts this workflow. Its
// triggers (each on a connector's event, edited on that connector's page,
// or on an interface's event, which any connector implementing it reports),
// the workflows that run it as a step, and triggering it manually.
import { ExternalLink } from 'lucide-vue-next'
import { useRouter, type RouteLocationRaw } from 'vue-router'
import type { Trigger } from '../api'
import { eventNoun, eventSource, interfaceOf, useKinds } from '../kinds'
import { byLink, filterWords, repeatQuestion, repeatWords } from '../triggers'

defineEmits<{ ask: [] }>()
const props = defineProps<{
  project: string
  workflow: string
  triggers: Trigger[]
  /** Workflows that run this one as a step. */
  usedBy: string[]
  /** It has a workspace of its own, so Start a run lists it. */
  startable: boolean
  /** Not saved yet: nothing can start it. */
  unsaved?: boolean
}>()

// Links open in a new tab: following one mustn't leave the editor and its
// unsaved changes without a word.
const router = useRouter()
const href = (to: RouteLocationRaw) => router.resolve(to).href

const kinds = useKinds()
// A trigger on an interface's event shows on the page of every connector
// implementing it: the Connectors page lists them.
const editPage = (t: Trigger) => ({
  path: interfaceOf(kinds.value, t.on.event) ? '/connectors' : `/connectors/${encodeURIComponent(t.on.event.split('.')[0] ?? '')}`,
  query: { project: props.project },
})
const editWords = (t: Trigger) => (interfaceOf(kinds.value, t.on.event) ? 'Edit on Connectors' : `Edit on ${eventSource(kinds.value, t.on.event)}`)
const resource = (t: Trigger) => eventNoun(kinds.value, t.on.event)
</script>

<template>
  <div class="pane-body">
    <p v-if="unsaved" class="card pad faint">Save the workflow first. Then add a trigger on a connector's event to start it on its own.</p>

    <template v-else>
      <section>
        <h3>Triggers <span class="faint">{{ triggers.length }}</span></h3>
        <p v-if="!triggers.length && !startable" class="card pad faint">
          It can't be triggered, by an event or manually: it has no <span class="mono">workspace</span> of its own, so it runs only as a step of another workflow.
        </p>
        <p v-else-if="!triggers.length" class="card pad faint">
          No trigger starts it. Ask Minimill in the chat to add one, or add one yourself on a connector's event, on the
          <a :href="href({ path: '/connectors', query: { project } })" target="_blank" rel="noopener">Connectors<ExternalLink :size="12" class="ext" aria-hidden="true" /></a> page.
          <button class="ask" @click="$emit('ask')">Ask Minimill to add one</button>
        </p>
        <div v-else class="card list">
          <div v-for="t in triggers" :key="t.id" class="row trigger">
            <div class="what">
              <dl>
                <dt>Event source</dt>
                <dd>{{ eventSource(kinds, t.on.event) }}</dd>
                <dt>Event name</dt>
                <dd class="mono">{{ t.on.event }}</dd>
                <dt>Status</dt>
                <dd v-if="t.enabled">On</dd>
                <dd v-else class="off">Off: it doesn't start runs until you turn it on</dd>
                <template v-if="t.on.if">
                  <dt>If</dt>
                  <dd class="mono">{{ filterWords(t.on.if) }}</dd>
                </template>
                <template v-for="(v, k) in t.on.with" :key="k">
                  <dt>{{ k }}</dt>
                  <dd class="mono">{{ v }}</dd>
                </template>
                <dt>Work item</dt>
                <dd v-if="byLink(t)">The ticket whose run opened the {{ resource(t) }}</dd>
                <dd v-else-if="t.work_item.key" class="mono">{{ t.work_item.key }}</dd>
                <dd v-else-if="resource(t) === 'event'">a new one for each event</dd>
                <dd v-else>the {{ resource(t) }} the event is about</dd>
                <template v-if="byLink(t) || resource(t) !== 'event' || t.work_item.key">
                  <dt>{{ repeatQuestion(byLink(t) ? 'ticket' : resource(t)) }}</dt>
                  <dd>{{ repeatWords(t.repeat) }}</dd>
                </template>
                <template v-if="t.when">
                  <dt>When</dt>
                  <dd class="mono">{{ t.when }}</dd>
                </template>
                <template v-for="(v, k) in t.inputs" :key="`in-${k}`">
                  <dt>Input <span class="mono">{{ k }}</span></dt>
                  <dd class="mono">{{ v }}</dd>
                </template>
              </dl>
              <p v-if="t.broken" class="error small">{{ t.broken }}</p>
            </div>
            <a class="button small" :href="href(editPage(t))" target="_blank" rel="noopener">{{ editWords(t) }}<ExternalLink :size="12" class="ext" aria-hidden="true" /></a>
          </div>
        </div>
      </section>

      <section v-if="usedBy.length">
        <h3>As a step</h3>
        <p class="card pad">
          Runs when
          <template v-for="(w, i) in usedBy" :key="w"
            >{{ i ? (i === usedBy.length - 1 ? ' or ' : ', ') : '' }}<a :href="href({ path: '/workflows/edit', query: { project, name: w } })" target="_blank" rel="noopener" class="mono">{{ w }}<ExternalLink :size="12" class="ext" aria-hidden="true" /></a></template
          >
          reaches the step that uses it.
        </p>
      </section>

      <section v-if="startable">
        <h3>Trigger manually</h3>
        <p class="card pad">
          <a :href="href({ path: '/start', query: { project, workflow } })" target="_blank" rel="noopener">Run this workflow manually<ExternalLink :size="12" class="ext" aria-hidden="true" /></a>, with your own input.
        </p>
      </section>
    </template>
  </div>
</template>

<style scoped>
.pane-body {
  display: flex;
  flex-direction: column;
  gap: var(--space-5);
  overflow: auto;
}
h3 {
  margin: 0 0 var(--space-2);
  font-size: var(--text-base);
  font-weight: 600;
}
.pad {
  margin: 0;
  padding: var(--space-3) var(--space-4);
}
.trigger {
  display: flex;
  align-items: flex-start;
  gap: var(--space-4);
  padding: var(--space-3) var(--space-4);
}
.what {
  flex: 1;
  min-width: 0;
}
.off {
  color: var(--you);
}
dl {
  display: grid;
  grid-template-columns: max-content 1fr;
  gap: var(--space-1) var(--space-4);
  margin: 0;
  font-size: var(--text-base);
}
dt {
  color: var(--muted);
}
dd {
  margin: 0;
  overflow-wrap: anywhere;
}
.error {
  margin: var(--space-2) 0 0;
}
.ext {
  margin-left: var(--space-1);
  vertical-align: -1px;
}
.ask {
  display: block;
  margin-top: var(--space-3);
}
</style>
