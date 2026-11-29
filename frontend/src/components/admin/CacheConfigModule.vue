<script setup lang="ts">
defineProps<{ title: string; hint?: string; stage?: string }>()
</script>

<template>
  <fieldset class="min-w-0 space-y-4 rounded-xl border border-gray-200 bg-white p-4 dark:border-dark-700 dark:bg-dark-900">
    <legend class="max-w-full px-2 text-sm font-semibold text-gray-900 dark:text-white">
      <span v-if="stage" class="mr-2 text-xs font-normal text-primary-600 dark:text-primary-400">{{ stage }}</span>{{ title }}
    </legend>
    <p v-if="hint" class="text-xs leading-5 text-gray-500 dark:text-dark-400">{{ hint }}</p>
    <slot />
  </fieldset>
</template>
