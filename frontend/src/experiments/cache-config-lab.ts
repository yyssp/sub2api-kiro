import { createApp } from 'vue'
import { createPinia } from 'pinia'
import { createI18n } from 'vue-i18n'
import zh from '@/i18n/locales/zh'
import CacheConfigLab from './CacheConfigLab.vue'
import '@/style.css'
createApp(CacheConfigLab).use(createPinia()).use(createI18n({legacy:false,locale:'zh',messages:{zh},warnHtmlMessage:false})).mount('#app')
