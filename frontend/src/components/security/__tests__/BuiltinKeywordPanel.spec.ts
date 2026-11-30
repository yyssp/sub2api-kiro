import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import BuiltinKeywordPanel from '../BuiltinKeywordPanel.vue'
import Select from '@/components/common/Select.vue'
const mocks = vi.hoisted(() => ({listBuiltin:vi.fn(),updateBuiltin:vi.fn(),showError:vi.fn(),showSuccess:vi.fn()}))
vi.mock('@/api/admin/securityPolicy', () => mocks)
vi.mock('@/stores/app', () => ({useAppStore:()=>mocks}))
vi.mock('vue-i18n',()=>({useI18n:()=>({t:(key:string,p?:Record<string,number>)=>p ? JSON.stringify(p) : key})}))
beforeEach(()=>{
 vi.clearAllMocks()
 mocks.listBuiltin.mockResolvedValue({count:3,keywords:[{keyword:'Alpha',category:'crack',enabled:true},{keyword:'Beta',category:'reverse',enabled:true},{keyword:'Gamma',category:'crack',enabled:false}]})
 mocks.updateBuiltin.mockResolvedValue({updated:1})
})
describe('builtin keyword selection',()=>{
 it('shows words and categories and saves individual choices',async()=>{
  const w=mount(BuiltinKeywordPanel);await flushPromises()
  expect(w.text()).toContain('Alpha');expect(w.text()).toContain('cat_reverse')
  expect(w.emitted('loaded')?.[0]).toEqual([3])
  await w.get('[aria-label="Alpha"]').trigger('click');await flushPromises()
  expect(mocks.updateBuiltin).toHaveBeenCalledWith([{keyword:'Alpha',enabled:false}])
  expect(w.get('[aria-label="Alpha"]').attributes('aria-checked')).toBe('false');w.unmount()
 })
 it('applies search/category and bulk changes only to visible changed words',async()=>{
  const w=mount(BuiltinKeywordPanel);await flushPromises()
  await w.findComponent(Select).vm.$emit('update:modelValue','crack');await flushPromises()
  expect(w.find('[aria-label="Beta"]').exists()).toBe(false)
  const bulk=w.findAll('button').find(b=>b.text()==='admin.riskControl.secpol.disableFiltered')!
  await bulk.trigger('click');await flushPromises()
  expect(mocks.updateBuiltin).toHaveBeenCalledWith([{keyword:'Alpha',enabled:false}])
  await w.get('input').setValue('GAM');expect(w.findAll('[role="switch"]')).toHaveLength(1)
  expect(w.text()).toContain('Gamma');w.unmount()
 })
 it.each([
  {action:'enableAll',expected:[{keyword:'Alpha',enabled:true},{keyword:'Beta',enabled:true},{keyword:'Gamma',enabled:true}]},
  {action:'disableAll',expected:[{keyword:'Alpha',enabled:false},{keyword:'Beta',enabled:false},{keyword:'Gamma',enabled:false}]},
 ])('applies $action to hidden keywords even when search has no results',async({action,expected})=>{
  const w=mount(BuiltinKeywordPanel);await flushPromises()
  await w.get('input').setValue('no matching keyword')
  expect(w.findAll('[role="switch"]')).toHaveLength(0)
  const button=w.findAll('button').find(b=>b.text()===`admin.riskControl.secpol.${action}`)!
  await button.trigger('click');await flushPromises()
  expect(mocks.updateBuiltin).toHaveBeenCalledWith(expected)
  await w.get('input').setValue('')
  expect(w.findAll('[role="switch"]').every(b=>b.attributes('aria-checked')===String(action==='enableAll'))).toBe(true)
  w.unmount()
 })
 it('retains displayed state when saving fails and prevents duplicate pending writes',async()=>{
  let reject!:(e:Error)=>void;mocks.updateBuiltin.mockReturnValue(new Promise((_r,r)=>{reject=r}))
  const w=mount(BuiltinKeywordPanel);await flushPromises()
  await w.get('[aria-label="Alpha"]').trigger('click')
  expect(w.get('[aria-label="Beta"]').attributes('disabled')).toBeDefined()
  reject(new Error('failed'));await flushPromises()
  expect(w.get('[aria-label="Alpha"]').attributes('aria-checked')).toBe('true')
  expect(mocks.showError).toHaveBeenCalledOnce();w.unmount()
 })
 it('shows load errors and retries without presenting false enabled defaults',async()=>{
  mocks.listBuiltin.mockRejectedValueOnce(new Error('offline'))
  const w=mount(BuiltinKeywordPanel);await flushPromises()
  expect(w.find('[role="alert"]').exists()).toBe(true);expect(w.find('[role="switch"]').exists()).toBe(false)
  await w.get('button').trigger('click');await flushPromises()
  expect(w.findAll('[role="switch"]')).toHaveLength(3);w.unmount()
 })
})
