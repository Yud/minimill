<script setup lang="ts">
// Asks before deleting a workflow, on the Workflows page and in the editor.
// If it has child workflows nothing else uses, you choose whether they go
// too: then all are deleted, or none.
import { ChevronRight } from 'lucide-vue-next'
import { CollapsibleContent, CollapsibleRoot, CollapsibleTrigger } from 'reka-ui'
import { computed, ref } from 'vue'
import { api, type WorkflowDoc } from '../api'
import { childrenOf } from '../workflowList'
import ChoiceGroup from './ChoiceGroup.vue'
import ChoiceItem from './ChoiceItem.vue'
import ConfirmDialog from './ConfirmDialog.vue'

const props = defineProps<{ project: string }>()
const emit = defineEmits<{ deleted: [] }>()

const open = ref(false)
const doc = ref<WorkflowDoc>()
const children = ref<WorkflowDoc[]>([])
/** Child workflows that stay either way: other workflows use them. */
const shared = ref<string[]>([])
const choice = ref<'delete' | 'keep'>('delete')
const users = computed(() => doc.value?.used_by.filter((u) => u !== doc.value?.name) ?? [])

/**
 * Opens the dialog. It reads the folders first: the server refuses to
 * delete one that changed since. hash is the version you have open, if any.
 */
async function ask(name: string, hash?: string) {
  const project = props.project
  const [d, list] = await Promise.all([api.workflow(project, name), api.workflows(project)])
  const found = childrenOf(list.data, name)
  const docs = await Promise.all(found.own.map((c) => api.workflow(project, c)))
  if (project !== props.project) return
  doc.value = hash ? { ...d.data, hash } : d.data
  children.value = docs.map((c) => c.data)
  shared.value = found.shared
  choice.value = 'delete'
  open.value = true
}
defineExpose({ ask })

async function doDelete() {
  const d = doc.value!
  if (children.value.length && !users.value.length && choice.value === 'delete') {
    await api.applyWorkflowChanges(props.project, [d, ...children.value].map((w) => ({ name: w.name, origin: 'project', hash: w.hash, delete: true })))
  } else {
    await api.deleteWorkflow(props.project, d)
  }
  emit('deleted')
}
</script>

<template>
  <ConfirmDialog v-model:open="open" :title="users.length ? `${doc?.name} can't be deleted` : `Are you sure you want to delete ${doc?.name}?`" :blocked="users.length > 0" confirm-label="Delete" cancel-label="Cancel" danger :action="doDelete">
    <p v-if="users.length">Used by {{ users.join(', ') }}. Change {{ users.length > 1 ? 'those workflows' : 'that workflow' }} first.</p>
    <ChoiceGroup v-else-if="children.length" v-model="choice" aria-label="Child workflows">
      <CollapsibleRoot class="option">
        <div class="line">
          <ChoiceItem value="delete">Also delete {{ children.length }} child workflow{{ children.length > 1 ? 's' : '' }}</ChoiceItem>
          <CollapsibleTrigger class="icon show" aria-label="Show the child workflows"><ChevronRight :size="16" aria-hidden="true" /></CollapsibleTrigger>
        </div>
        <CollapsibleContent class="names">
          <ul>
            <li v-for="c in children" :key="c.name">{{ c.name }}</li>
          </ul>
          <p v-if="shared.length" class="faint">Kept, because other workflows use them: {{ shared.join(', ') }}</p>
        </CollapsibleContent>
      </CollapsibleRoot>
      <div class="line"><ChoiceItem value="keep">Keep child workflows</ChoiceItem></div>
    </ChoiceGroup>
  </ConfirmDialog>
</template>

<style scoped>
.choices {
  margin-top: var(--space-4);
}
.line {
  display: flex;
  align-items: center;
  gap: var(--space-1);
  min-height: var(--control);
}
.show[data-state='open'] svg {
  transform: rotate(90deg);
}
.names {
  max-height: 40vh;
  overflow: auto;
}
.names p {
  margin: 0 0 var(--space-2) var(--space-5);
}
</style>
