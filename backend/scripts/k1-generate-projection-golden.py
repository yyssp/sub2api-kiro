#!/usr/bin/env python3
"""Compile unchanged source field-pipeline functions and generate parity fixtures."""
import argparse
import json
from pathlib import Path
import subprocess
import tempfile

p=argparse.ArgumentParser(description=__doc__)
p.add_argument('--source',type=Path,required=True)
p.add_argument('--output',type=Path,required=True)
a=p.parse_args()
commit='4865c65751565946c788eeb094beac05afa93f13'
src=subprocess.check_output(['git','show',commit+':src/anthropic/cache.rs'],cwd=a.source,text=True)
def function(name,start=0):
 pos=src.index('fn '+name+'(',start);end=src.index('{',pos);depth=1;i=end+1
 while depth:
  depth+=(src[i]=='{')-(src[i]=='}');i+=1
 return src[pos:i]
prefix='#[derive(Clone,Copy)]enum ReportedUsageFieldMode{Raw,Preserve,SampleMax,SampleTarget}\n#[derive(Clone,Copy)]struct ReportedUsageFieldPolicy{mode:ReportedUsageFieldMode,max_tokens:i32,target_tokens:i32,normal_max_multiplier:f64,move_delta_to_cache_read:bool}\n#[derive(Clone,Copy)]struct ReportedUsagePathPolicy{enabled:bool,output_uplift_min_tokens:i32,output_uplift_percent:u32,final_output_guard_enabled:bool,final_output_max_tokens:i32,final_output_jitter_min_tokens:i32,final_output_jitter_max_tokens:i32,input:ReportedUsageFieldPolicy,output:ReportedUsageFieldPolicy,cache_read:ReportedUsageFieldPolicy,cache_creation:ReportedUsageFieldPolicy,final_cache_read_max_tokens:i32,final_cache_read_jitter_min_tokens:i32,final_cache_read_jitter_max_tokens:i32,final_cache_creation_max_tokens:i32,final_cache_creation_jitter_min_tokens:i32,final_cache_creation_jitter_max_tokens:i32}\n#[derive(Clone,Copy)]struct CacheUsage{total_input_tokens:i32,input_tokens:i32,output_tokens:i32,cache_creation_input_tokens:i32,cache_read_input_tokens:i32,cache_creation_5m_input_tokens:i32,cache_creation_1h_input_tokens:i32}\n#[derive(Clone,Copy)]struct ReportedCacheCreationPolicy{target_tokens:i32,normal_max_multiplier:f64,seed:u64}\nstruct ReportedCacheUsagePolicy{policy:ReportedUsagePathPolicy,seed:u64}\n\n\nimpl ReportedUsageFieldPolicy {fn normalized(self)->Self{self}}\n#[derive(Clone,Copy)]struct RawUsage{input_tokens:i32,output_tokens:i32,cache_creation_input_tokens:i32,cache_read_input_tokens:i32,cache_creation_5m_input_tokens:i32,cache_creation_1h_input_tokens:i32}\n'
main='fn main(){\n let input=ReportedUsageFieldPolicy{mode:ReportedUsageFieldMode::SampleMax,max_tokens:40000,target_tokens:0,normal_max_multiplier:1.1,move_delta_to_cache_read:true};\n let preserve=ReportedUsageFieldPolicy{mode:ReportedUsageFieldMode::Preserve,max_tokens:0,target_tokens:0,normal_max_multiplier:1.1,move_delta_to_cache_read:false};\n let output=ReportedUsageFieldPolicy{mode:ReportedUsageFieldMode::Raw,..preserve};\n let creation=ReportedUsageFieldPolicy{mode:ReportedUsageFieldMode::SampleTarget,target_tokens:300000,normal_max_multiplier:1.5,..preserve};\n let cfg=ReportedUsagePathPolicy{enabled:true,input,output,cache_read:preserve,cache_creation:creation,output_uplift_min_tokens:1000,output_uplift_percent:80,final_output_guard_enabled:true,final_output_max_tokens:600000,final_output_jitter_min_tokens:23456,final_output_jitter_max_tokens:54321,final_cache_read_max_tokens:650000,final_cache_read_jitter_min_tokens:23456,final_cache_read_jitter_max_tokens:54321,final_cache_creation_max_tokens:600000,final_cache_creation_jitter_min_tokens:23456,final_cache_creation_jitter_max_tokens:54321};\n let mut first=true;println!("[");\n for seed in 1..=64u64{for request in [47,1000,40000,194873,600000]{for read in [0,20000,640000]{for write in [0,10000,400000]{\n let u=CacheUsage{total_input_tokens:request,input_tokens:request/20,output_tokens:2133,cache_read_input_tokens:read,cache_creation_input_tokens:write,cache_creation_5m_input_tokens:write*3/5,cache_creation_1h_input_tokens:write-write*3/5};\n let raw=RawUsage{input_tokens:request,output_tokens:2133,cache_read_input_tokens:0,cache_creation_input_tokens:0,cache_creation_5m_input_tokens:0,cache_creation_1h_input_tokens:0};\n let result=u.with_reported_cache_usage_policy_and_raw_evidence(ReportedCacheUsagePolicy{policy:cfg,seed},raw,read>0);\n if !first{println!(",");}first=false;\n print!("{{\\"seed\\":{},\\"request\\":{},\\"candidate_input\\":{},\\"read\\":{},\\"write\\":{},\\"expected_input\\":{},\\"expected_output\\":{},\\"expected_read\\":{},\\"expected_write\\":{},\\"expected_five\\":{},\\"expected_hour\\":{}}}",seed,request,request/20,read,write,result.input_tokens,result.output_tokens,result.cache_read_input_tokens,result.cache_creation_input_tokens,result.cache_creation_5m_input_tokens,result.cache_creation_1h_input_tokens);\n }}}}println!("\\n]");}'
code=prefix
for impl,names in [
 ('RawUsage',['normalized','total_input_tokens']),
 ('CacheUsage',['from_raw_usage','reported_total_input_tokens','with_reported_cache_usage_policy_and_raw_evidence']),
 ('ReportedCacheCreationPolicy',['normal_max_tokens','sample','random_for_usage']),
 ('ReportedCacheUsagePolicy',['reports_local_prompt_cache','field_base_value','input_base_value','input_moves_delta_to_cache_read','sample_output','sample_cache_read','sample_cache_creation','sample_input','sample_field','random_for_usage','apply_output_post_processing','final_output_guard_enabled','output_uplift_would_apply','apply_output_uplift','apply_final_output_guard','apply_final_standard_cache_guards','apply_final_cache_read_guard','apply_final_cache_creation_guard','apply_final_cache_read_guard_for_standard_fields','apply_final_cache_creation_guard_for_standard_fields','final_cache_read_effective_cap','final_cache_creation_effective_cap','final_output_effective_cap']),
]:
 start=src.index('impl '+impl)
 code+='impl '+impl+'{'+''.join(function(n,start) for n in names)+'}\n'
for name in ['splitmix64','percent_of','sample_in_range','sample_zero_based_range','uplift_tokens_by_percent','add_input_delta_to_reported_cache','add_cache_creation_delta','cap_cache_creation_breakdown']:
 code+=function(name)+'\n'
code+=main
with tempfile.TemporaryDirectory(prefix='k1-source-golden-') as tmp:
 source=Path(tmp)/'projection.rs';binary=Path(tmp)/'projection'
 source.write_text(code)
 subprocess.run(['rustc','-C','linker=/usr/bin/clang','-o',str(binary),str(source)],check=True)
 result=subprocess.check_output([str(binary)])
 assert len(json.loads(result))==2880
 a.output.write_bytes(result)
 print('source field-pipeline cases:',len(json.loads(result)))
