<script setup lang="ts">
// A long list, in its slot, with page controls above and below it; just
// the list when it fits on one page.
import { PaginationEllipsis, PaginationList, PaginationListItem, PaginationNext, PaginationPrev, PaginationRoot } from 'reka-ui'
import { ChevronLeft, ChevronRight } from 'lucide-vue-next'
import { nextTick, ref } from 'vue'
import { pageSize } from '../pages'

defineProps<{ page: number; total: number }>()
const emit = defineEmits<{ 'update:page': [page: number] }>()

const box = ref<HTMLElement>()
async function go(p: number) {
  emit('update:page', p)
  await nextTick()
  // From the controls at the bottom, go to the new page's top.
  if (box.value && box.value.getBoundingClientRect().top < 0) box.value.scrollIntoView({ block: 'start' })
}
</script>

<template>
  <div ref="box">
    <template v-for="place in ['top', 'bottom']" :key="place">
      <slot v-if="place === 'bottom'" />
      <PaginationRoot
        v-if="total > pageSize"
        :page="page"
        :total="total"
        :items-per-page="pageSize"
        :sibling-count="1"
        show-edges
        class="pager"
        :class="place"
        :aria-label="`Pages, ${place}`"
        @update:page="go"
      >
        <span class="faint">{{ (page - 1) * pageSize + 1 }}–{{ Math.min(page * pageSize, total) }} of {{ total }}</span>
        <PaginationList v-slot="{ items }" class="pages">
          <PaginationPrev class="page-btn" aria-label="Previous page"><ChevronLeft :size="16" /></PaginationPrev>
          <template v-for="(item, i) in items" :key="i">
            <PaginationListItem v-if="item.type === 'page'" :value="item.value" class="page-btn">{{ item.value }}</PaginationListItem>
            <PaginationEllipsis v-else :index="i" class="faint">…</PaginationEllipsis>
          </template>
          <PaginationNext class="page-btn" aria-label="Next page"><ChevronRight :size="16" /></PaginationNext>
        </PaginationList>
      </PaginationRoot>
    </template>
  </div>
</template>

<style scoped>
/* The count on the left, the controls in the middle. */
.pager {
  display: grid;
  grid-template-columns: 1fr auto 1fr;
  align-items: center;
}
.top {
  margin-bottom: var(--space-6);
}
.bottom {
  margin-top: var(--space-6);
}
.pages {
  display: flex;
  align-items: center;
  gap: var(--space-1);
}
.page-btn {
  min-width: 30px;
  padding: var(--space-1) var(--space-2);
  display: grid;
  place-items: center;
  font-size: var(--text-base);
}
/* No arrow on the first or last page; its space stays, so the numbers
   don't move. */
.page-btn:disabled {
  visibility: hidden;
}
.page-btn[data-selected] {
  background: var(--accent-bg);
  border-color: var(--accent);
  color: var(--accent);
}
</style>
