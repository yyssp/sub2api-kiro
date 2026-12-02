<script setup lang="ts">
defineProps<{ title: string; hint?: string; stage?: string }>()
</script>

<template>
  <section :data-cache-module="title" class="min-w-0 space-y-3 border-b border-gray-100 pb-5 last:border-b-0 last:pb-0 dark:border-dark-800">
    <div class="space-y-1">
      <h4 v-if="title" class="text-sm font-semibold text-gray-900 dark:text-white">
        <span v-if="stage" class="mr-2 text-xs font-normal text-primary-600 dark:text-primary-400">{{ stage }}</span>{{ title }}
      </h4>
      <p v-if="hint" class="text-xs leading-5 text-gray-500 dark:text-dark-400">{{ hint }}</p>
    </div>
    <slot />
  </section>
</template>
