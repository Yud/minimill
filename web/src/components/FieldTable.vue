<script setup lang="ts">
// A schema's fields as a table: an event's payload, or an action's input or
// output (schema.ts). Required shows only where it means something: inputs.
import { computed } from 'vue'
import type { JsonSchema } from '../api'
import { schemaRows } from '../schema'

const props = defineProps<{ schema?: JsonSchema; showRequired?: boolean; empty?: string }>()
const rows = computed(() => schemaRows(props.schema))
</script>

<template>
  <p v-if="!rows.length" class="faint small">{{ empty ?? 'No fields.' }}</p>
  <table v-else class="field-table">
    <thead>
      <tr>
        <th>Field</th>
        <th>Type</th>
        <th v-if="showRequired">Required</th>
        <th>What it is</th>
      </tr>
    </thead>
    <tbody>
      <tr v-for="r in rows" :key="r.path">
        <td class="mono name" :style="{ paddingLeft: `${8 + r.depth * 16}px` }">{{ r.path }}</td>
        <td class="type">{{ r.type }}</td>
        <td v-if="showRequired" class="req">{{ r.required ? 'Yes' : 'No' }}</td>
        <td>
          <span v-if="r.description">{{ r.description }}</span>
          <span v-if="r.values" class="values">
            <span class="faint">{{ r.description ? ' · one of ' : 'One of ' }}</span>
            <template v-for="(v, i) in r.values" :key="v">{{ i ? ', ' : '' }}<code>{{ v }}</code></template>
          </span>
        </td>
      </tr>
    </tbody>
  </table>
</template>

<style scoped>
.field-table {
  width: 100%;
  border-collapse: collapse;
  font-size: var(--text-base);
}
th {
  text-align: left;
  font-weight: 500;
  color: var(--muted);
  padding: var(--space-1) var(--space-2);
  border-bottom: 1px solid var(--border);
}
td {
  padding: var(--space-1) var(--space-2);
  border-bottom: 1px solid var(--border);
  vertical-align: top;
}
tr:last-child td {
  border-bottom: none;
}
.name {
  white-space: nowrap;
}
.type,
.req {
  white-space: nowrap;
  color: var(--text-2);
}
.small {
  font-size: var(--text-sm);
}
</style>
