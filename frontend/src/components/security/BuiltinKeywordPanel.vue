<template>
  <fieldset class="min-w-0 space-y-3 rounded-lg border border-gray-200 p-4 dark:border-dark-700" data-test="builtin-keywords">
    <legend class="px-1 text-sm font-semibold">{{ t('admin.riskControl.secpol.builtinTitle') }}</legend>
    <p class="text-xs leading-5 text-gray-500 dark:text-gray-400">{{ t('admin.riskControl.secpol.builtinHint') }}</p>
    <div v-if="loading" class="flex justify-center py-6"><LoadingSpinner /></div>
    <div v-else-if="failed" role="alert" class="text-sm text-red-600">
      {{ t('admin.riskControl.secpol.loadFailed') }}
      <button type="button" class="btn btn-secondary ml-2" @click="load">{{ t('admin.riskControl.secpol.builtinRetry') }}</button>
    </div>
    <template v-else>
      <div class="flex flex-wrap items-center gap-2">
        <input v-model="search" type="search" class="input min-w-0 flex-1" :placeholder="t('admin.riskControl.secpol.builtinSearch')" :aria-label="t('admin.riskControl.secpol.builtinSearch')" />
        <Select v-model="category" :options="categoryOptions" class="w-full sm:w-36" :aria-label="t('admin.riskControl.secpol.category')" />
      </div>
      <div class="flex flex-wrap items-center gap-2">
        <span class="w-full text-xs text-gray-500 sm:mr-auto sm:w-auto" data-test="builtin-count">{{ t('admin.riskControl.secpol.builtinCount', { enabled: enabledCount, total: keywords.length, visible: visible.length }) }}</span>
        <button type="button" class="btn btn-secondary" :disabled="saving || enabledCount === keywords.length" @click="update(keywords, true, true)">{{ t('admin.riskControl.secpol.enableAll') }}</button>
        <button type="button" class="btn btn-secondary" :disabled="saving || enabledCount === 0" @click="update(keywords, false, true)">{{ t('admin.riskControl.secpol.disableAll') }}</button>
      </div>
      <p class="text-xs text-gray-500">{{ t('admin.riskControl.secpol.allSelectionHint') }}</p>
      <div v-if="search.trim() || category" class="flex flex-wrap items-center gap-2">
        <span class="mr-auto text-xs text-gray-500">{{ t('admin.riskControl.secpol.filteredSelection') }}</span>
        <button type="button" class="btn btn-secondary" :disabled="saving || !visible.some(word => !word.enabled)" @click="update(visible, true)">{{ t('admin.riskControl.secpol.enableFiltered') }}</button>
        <button type="button" class="btn btn-secondary" :disabled="saving || !visible.some(word => word.enabled)" @click="update(visible, false)">{{ t('admin.riskControl.secpol.disableFiltered') }}</button>
      </div>
      <div v-if="visible.length" class="grid max-h-80 grid-cols-1 gap-2 overflow-y-auto rounded-lg bg-gray-50 p-2 dark:bg-dark-800 sm:grid-cols-2" :aria-busy="saving">
        <label v-for="word in visible" :key="word.keyword" class="flex min-w-0 items-center gap-3 rounded-md bg-white px-3 py-2 dark:bg-dark-900">
          <Toggle :model-value="word.enabled" :disabled="saving" :aria-label="word.keyword" @update:model-value="update([word], $event)" />
          <span class="min-w-0 flex-1"><span class="block break-words text-sm">{{ word.keyword }}</span><span class="text-xs text-gray-500">{{ t(`admin.riskControl.secpol.cat_${word.category}`) }}</span></span>
        </label>
      </div>
      <p v-else class="py-4 text-center text-sm text-gray-500">{{ t('admin.riskControl.secpol.builtinNoMatch') }}</p>
      <p class="text-xs leading-5 text-gray-500">{{ t('admin.riskControl.secpol.builtinIndependent') }}</p>
    </template>
  </fieldset>
</template>

<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { listBuiltin, updateBuiltin } from '@/api/admin/securityPolicy'
import type { SecurityPolicyKeywordSeed } from '@/types'
import { useAppStore } from '@/stores/app'
import Select from '@/components/common/Select.vue'
import Toggle from '@/components/common/Toggle.vue'
import LoadingSpinner from '@/components/common/LoadingSpinner.vue'

const emit = defineEmits<{ loaded: [count: number] }>()
const { t } = useI18n()
const appStore = useAppStore()
const keywords = ref<SecurityPolicyKeywordSeed[]>([])
const loading = ref(true), failed = ref(false), saving = ref(false)
const search = ref(''), category = ref('')
const enabledCount = computed(() => keywords.value.filter(word => word.enabled).length)
const categoryOptions = computed(() => [
  { value: '', label: t('admin.riskControl.secpol.allCategories') },
  ...['crack', 'reverse', 'pentest', 'privesc', 'evasion'].map(value => ({value, label: t(`admin.riskControl.secpol.cat_${value}`)})),
])
const visible = computed(() => keywords.value.filter(word => (!category.value || category.value === word.category) && word.keyword.toLocaleLowerCase().includes(search.value.trim().toLocaleLowerCase())))
async function load() {
  loading.value = true; failed.value = false
  try { const result = await listBuiltin(); keywords.value = result.keywords; emit('loaded', result.count) }
  catch { failed.value = true }
  finally { loading.value = false }
}
async function update(words: SecurityPolicyKeywordSeed[], enabled: boolean, entirePackage = false) {
  if (saving.value) return
  const changes = entirePackage ? words : words.filter(word => word.enabled !== enabled)
  if (!changes.length) return
  saving.value = true
  try {
    await updateBuiltin(changes.map(word => ({keyword: word.keyword, enabled})))
    changes.forEach(word => { word.enabled = enabled })
    appStore.showSuccess(t('admin.riskControl.secpol.builtinSaved'))
  } catch { appStore.showError(t('admin.riskControl.secpol.saveFailed')) }
  finally { saving.value = false }
}
onMounted(load)
</script>
