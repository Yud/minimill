<script setup lang="ts">
// A keyboard hint, like ⌥N.
</script>

<template>
  <kbd class="kbd"><slot /></kbd>
</template>

<style>
.kbd {
  display: inline-flex;
  align-items: center;
  min-height: 18px;
  padding: 0 var(--space-1);
  border: 1px solid currentColor;
  border-radius: var(--radius-sm);
  font-family: var(--mono);
  font-size: var(--text-xs);
  line-height: 1;
  opacity: 0.75;
}
</style>
